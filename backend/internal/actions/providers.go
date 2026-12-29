package actions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/memory"

	"golang.org/x/sync/errgroup"
)

const gmailQuotaWindow = 65 * time.Second

// UpstreamError represents a non-2xx response returned by an upstream OAuth/REST provider.
type UpstreamError struct {
	Status  int
	RetryAt time.Time
	Reason  string
}

// Error formats the HTTP status and optional upstream error reason.
func (e UpstreamError) Error() string {
	message := fmt.Sprintf("provider returned HTTP %d", e.Status)
	if e.Reason != "" {
		message += " (" + e.Reason + ")"
	}
	return message
}

// IsHTTP reports whether err unwraps to an UpstreamError with HTTP status.
func IsHTTP(err error, status int) bool {
	var e UpstreamError
	return errors.As(err, &e) && e.Status == status
}

// RateLimited reports whether err carries a provider rate-limit retry timestamp.
func RateLimited(err error) bool {
	var upstream UpstreamError
	return errors.As(err, &upstream) && !upstream.RetryAt.IsZero()
}

// RejectedRefresh reports whether an OAuth error code indicates a revoked or expired refresh token.
func RejectedRefresh(code string) bool {
	switch code {
	case "invalid_grant", "bad_refresh_token", "expired_token":
		return true
	}
	return false
}

// HasScope reports whether space-delimited granted contains wanted.
func HasScope(granted, wanted string) bool {
	for _, s := range strings.Fields(granted) {
		if s == wanted {
			return true
		}
	}
	return false
}

// SelectedCalendar reports whether calendar is allowed by c's configured selection.
func SelectedCalendar(c core.Connection, calendar string) bool {
	return len(c.Config.Selected) == 0 && calendar == "primary" || core.ContainsFold(c.Config.Selected, calendar)
}

// Do executes req using s.deps.Client and decodes any JSON response into out.
func (s *Service) Do(req *http.Request, out any) error {
	return RequestJSON(s.deps.Client, req, out)
}

// RequestJSON performs req with client and decodes the provider response into out.
func RequestJSON(client *http.Client, req *http.Request, out any) error {
	res, err := client.Do(req)
	if err != nil {
		return errors.New("provider request unavailable")
	}
	defer res.Body.Close()
	return DecodeProviderResponse(res, out)
}

// DecodeProviderResponse decodes a provider HTTP response, translating non-2xx codes into UpstreamError.
func DecodeProviderResponse(res *http.Response, out any) error {
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		wait := time.Time{}
		if d, e := time.ParseDuration(res.Header.Get("Retry-After") + "s"); e == nil {
			wait = time.Now().Add(d)
		} else if t, e := http.ParseTime(res.Header.Get("Retry-After")); e == nil {
			wait = t
		}
		if wait.IsZero() && (res.StatusCode == 403 || res.StatusCode == 429) && res.Header.Get("X-RateLimit-Remaining") == "0" {
			var epoch int64
			_, _ = fmt.Sscan(res.Header.Get("X-RateLimit-Reset"), &epoch)
			if epoch > 0 {
				wait = time.Unix(epoch, 0)
			}
		}
		reason := ""
		if res.StatusCode == http.StatusBadRequest && res.Request != nil &&
			(res.Request.URL.Hostname() == "oauth2.googleapis.com" || res.Request.URL.Hostname() == "github.com" && res.Request.URL.Path == "/login/oauth/access_token") {
			var detail struct{ Error string }
			if json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&detail) == nil && RejectedRefresh(detail.Error) {
				reason = detail.Error
			}
		}
		if res.StatusCode == http.StatusForbidden && res.Request != nil && res.Request.URL.Hostname() == "gmail.googleapis.com" {
			var detail struct {
				Error struct{ Errors []struct{ Reason string } }
			}
			if json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&detail) == nil {
				for _, item := range detail.Error.Errors {
					switch item.Reason {
					case "userRateLimitExceeded", "rateLimitExceeded":
						reason = item.Reason
						window := time.Now().Add(gmailQuotaWindow)
						if wait.Before(window) {
							wait = window
						}
					case "dailyLimitExceeded", "domainPolicy", "insufficientPermissions":
						if reason == "" {
							reason = item.Reason
						}
					}
				}
			}
		}
		return UpstreamError{Status: res.StatusCode, RetryAt: wait, Reason: reason}
	}
	if out == nil {
		_, err := io.Copy(io.Discard, io.LimitReader(res.Body, 8192))
		return err
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 12<<20)).Decode(out); err != nil {
		return errors.New("invalid provider JSON")
	}
	return nil
}

// ProviderHTTP constructs an authenticated HTTP request for Gmail, Calendar, or GitHub.
func ProviderHTTP(ctx context.Context, access, method, endpoint string, input any) (*http.Request, error) {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		body = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.HasPrefix(endpoint, GHBase+"/") {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	return req, nil
}

// ProviderRequest sends an authenticated provider request and decodes out.
func (s *Service) ProviderRequest(ctx context.Context, access, method, endpoint string, input, out any) error {
	req, err := ProviderHTTP(ctx, access, method, endpoint, input)
	if err != nil {
		return err
	}
	return s.Do(req, out)
}

// ConditionalGet performs an ETag-conditional GET request.
func (s *Service) ConditionalGet(ctx context.Context, token, endpoint, etag string, out any) (string, bool, error) {
	req, err := ProviderHTTP(ctx, token, "GET", endpoint, nil)
	if err != nil {
		return "", false, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := s.deps.Client.Do(req)
	if err != nil {
		return "", false, errors.New("provider request unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified {
		return etag, false, nil
	}
	err = DecodeProviderResponse(res, out)
	return res.Header.Get("ETag"), true, err
}

// Connector returns the Connector implementation for provider, or nil if unsupported.
func (s *Service) Connector(provider string) Connector {
	switch provider {
	case "files":
		return filesConnector{s}
	case "gmail":
		return gmailConnector{s}
	case "github":
		return githubConnector{s}
	case "calendar":
		return calendarConnector{s}
	default:
		return nil
	}
}

// ConnectionOptionsHTTP serves GET /api/connections/{id}/options.
func (s *Service) ConnectionOptionsHTTP(w http.ResponseWriter, r *http.Request, owner, id string) {
	c, err := s.deps.LoadConnection(r.Context(), owner, id)
	if err != nil || c.Provider == "files" || s.Connector(c.Provider) == nil {
		core.Fail(w, 404, "Connection unavailable")
		return
	}
	tok, err := s.deps.AccessToken(r.Context(), c)
	if err != nil {
		core.Fail(w, 409, "Reconnect this provider")
		return
	}
	options, err := s.Connector(c.Provider).Options(r.Context(), c, tok)
	if err != nil {
		if IsHTTP(err, http.StatusUnauthorized) || errors.Is(err, core.ErrProviderReconnect) || strings.HasPrefix(err.Error(), "provider returned HTTP 401") {
			core.Fail(w, 409, "Reconnect this provider")
			return
		}
		core.Fail(w, 502, "Could not list authorized sources")
		return
	}
	core.Encode(w, 200, options)
}

type gmailConnector struct{ s *Service }
type githubConnector struct{ s *Service }
type calendarConnector struct{ s *Service }

func (gmailConnector) Options(context.Context, core.Connection, string) ([]SourceOption, error) {
	return []SourceOption{}, nil
}

// GmailHeader stores a MIME header name/value pair.
type GmailHeader struct{ Name, Value string }

// GmailPart models a recursive MIME part inside a Gmail message payload.
type GmailPart struct {
	MimeType, Filename string
	Headers            []GmailHeader
	Body               struct {
		Data, AttachmentId string
		Size               int
	}
	Parts []GmailPart
}

// GmailMessage mirrors the relevant fields of a Gmail API v1 message payload.
type GmailMessage struct {
	Id, ThreadId, InternalDate, Snippet string
	LabelIds                            []string
	Payload                             GmailPart
}

var tagRE = regexp.MustCompile(`(?s)<[^>]+>`)
var htmlInvisible = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>`)
var htmlMailQuote = regexp.MustCompile(`(?i)<blockquote\b|<(?:div|span)\b[^>]*\bclass\s*=\s*["'][^"']*\bgmail_quote\b`)
var noReplyMailbox = regexp.MustCompile(`(?i)^(?:no[-_.]?reply|do[-_.]?not[-_.]?reply)(?:[+._-].*)?@`)

// MimeBody extracts plain text (with HTML fallback stripped) and attachment filenames from p.
func MimeBody(p GmailPart) (string, []string) {
	if p.Filename != "" || p.Body.AttachmentId != "" {
		name := p.Filename
		if name == "" {
			name = p.MimeType
		}
		return "", []string{core.Truncate(name, 250)}
	}
	var body string
	var attachments []string
	if len(p.Parts) > 0 {
		for _, child := range p.Parts {
			text, files := MimeBody(child)
			attachments = append(attachments, files...)
			if text == "" {
				continue
			}
			if p.MimeType == "multipart/alternative" {
				if body == "" || child.MimeType == "text/plain" {
					body = text
				}
				continue
			}
			if body != "" {
				body += "\n"
			}
			body += text
		}
		return body, attachments
	}
	if p.MimeType != "text/plain" && p.MimeType != "text/html" {
		return "", nil
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(p.Body.Data, "="))
	if err != nil {
		return "", nil
	}
	body = string(data)
	if p.MimeType == "text/html" {
		body = htmlInvisible.ReplaceAllString(body, "")
		body = htmlMailQuote.ReplaceAllString(body, "\n> $0")
		body = html.UnescapeString(tagRE.ReplaceAllString(body, " "))
	}
	return strings.TrimSpace(body), nil
}

// NormalizeMail maps a GmailMessage into a memory.Source record or a deletion tombstone.
func NormalizeMail(m GmailMessage, c core.Connection) (memory.Source, error) {
	for _, label := range m.LabelIds {
		if label == "DRAFT" || label == "SPAM" || label == "TRASH" {
			return memory.Source{ID: m.Id, Deleted: true}, nil
		}
	}
	epoch, err := strconv.ParseInt(m.InternalDate, 10, 64)
	if err != nil {
		return memory.Source{}, errors.New("invalid Gmail timestamp")
	}
	headers := map[string]string{}
	for _, h := range m.Payload.Headers {
		headers[strings.ToLower(h.Name)] = h.Value
	}
	body, attachments := MimeBody(m.Payload)
	if body == "" {
		body = html.UnescapeString(m.Snippet)
	}
	s := memory.Source{ID: m.Id, Kind: "mail", Title: headers["subject"], Body: body, URL: "https://mail.google.com/mail/u/" + url.PathEscape(c.Account) + "/#all/" + url.PathEscape(m.ThreadId), At: time.UnixMilli(epoch).UTC()}
	if s.Title == "" {
		s.Title = "Email without subject"
	}
	s.Meta = memory.Metadata{Thread: m.ThreadId, From: headers["from"], To: headers["to"], MessageID: headers["message-id"], Attachments: attachments}
	for _, line := range []string{s.Meta.From, s.Meta.To, headers["cc"]} {
		people, _ := mail.ParseAddressList(line)
		for _, p := range people {
			s.Meta.People = append(s.Meta.People, p.Address)
		}
	}
	bulkCategory := false
	for _, label := range m.LabelIds {
		switch label {
		case "SENT":
			s.Meta.Outbound = true
		case "CATEGORY_PROMOTIONS", "CATEGORY_SOCIAL", "CATEGORY_FORUMS":
			bulkCategory = true
		}
	}
	if !s.Meta.Outbound {
		sender, _ := mail.ParseAddress(s.Meta.From)
		recipients, _ := mail.ParseAddressList(s.Meta.To)
		direct := len(recipients) == 1 && strings.EqualFold(recipients[0].Address, c.Account)
		autoSubmitted, _, _ := strings.Cut(headers["auto-submitted"], ";")
		autoSubmitted = strings.TrimSpace(autoSubmitted)
		precedence := strings.ToLower(strings.TrimSpace(headers["precedence"]))
		s.Meta.SkipMailSuggestions = bulkCategory || !direct || sender == nil ||
			noReplyMailbox.MatchString(sender.Address) ||
			headers["list-id"] != "" || headers["list-unsubscribe"] != "" ||
			(autoSubmitted != "" && !strings.EqualFold(autoSubmitted, "no")) ||
			precedence == "bulk" || precedence == "list" || precedence == "junk"
	}
	return s, nil
}

func (g gmailConnector) Sync(ctx context.Context, c core.Connection, tok string) (SyncBatch, error) {
	b := SyncBatch{Cursor: map[string]string{}}
	for k, v := range c.Cursor {
		b.Cursor[k] = v
	}
	ids, deleted := map[string]bool{}, map[string]bool{}
	history := b.Cursor["history"]
	if history != "" && b.Cursor["backfillPage"] == "" {
		q := url.Values{"startHistoryId": {history}, "maxResults": {"50"}}
		if page := b.Cursor["historyPage"]; page != "" {
			q.Set("pageToken", page)
		}
		var result struct {
			History []struct {
				MessagesAdded, MessagesDeleted, LabelsAdded, LabelsRemoved []struct{ Message struct{ ID string } }
			}
			HistoryID, NextPageToken string
		}
		err := g.s.ProviderRequest(ctx, tok, "GET", GmailBase+"/history?"+q.Encode(), nil, &result)
		if IsHTTP(err, 404) || IsHTTP(err, 400) && b.Cursor["historyPage"] != "" {
			history = ""
			b.Cursor = map[string]string{}
		} else if err != nil {
			return b, err
		} else {
			for _, item := range result.History {
				for _, changes := range [][]struct{ Message struct{ ID string } }{item.MessagesAdded, item.LabelsAdded, item.LabelsRemoved} {
					for _, entry := range changes {
						ids[entry.Message.ID] = true
					}
				}
				for _, entry := range item.MessagesDeleted {
					deleted[entry.Message.ID] = true
				}
			}
			if result.NextPageToken != "" {
				b.Cursor["historyPage"] = result.NextPageToken
				b.More = true
			} else {
				delete(b.Cursor, "historyPage")
				b.Cursor["history"] = result.HistoryID
			}
		}
	}
	if history == "" || b.Cursor["backfillPage"] != "" {
		if b.Cursor["history"] == "" {
			var profile struct{ HistoryID string }
			if err := g.s.ProviderRequest(ctx, tok, "GET", GmailBase+"/profile", nil, &profile); err != nil {
				return b, err
			}
			b.Cursor["history"] = profile.HistoryID
			b.Cursor["backfillAfter"] = strconv.FormatInt(time.Now().AddDate(0, 0, -c.Config.HistoryDays).Unix(), 10)
		}
		q := url.Values{"maxResults": {"60"}, "q": {"after:" + b.Cursor["backfillAfter"] + " -in:drafts"}}
		if page := b.Cursor["backfillPage"]; page != "" {
			q.Set("pageToken", page)
		}
		var result struct {
			Messages      []struct{ ID string }
			NextPageToken string
		}
		err := g.s.ProviderRequest(ctx, tok, "GET", GmailBase+"/messages?"+q.Encode(), nil, &result)
		if IsHTTP(err, 400) && q.Has("pageToken") {
			q.Del("pageToken")
			err = g.s.ProviderRequest(ctx, tok, "GET", GmailBase+"/messages?"+q.Encode(), nil, &result)
		}
		if err != nil {
			return b, err
		}
		for _, entry := range result.Messages {
			ids[entry.ID] = true
		}
		if result.NextPageToken != "" {
			b.More = true
			b.Cursor["backfillPage"] = result.NextPageToken
		} else {
			delete(b.Cursor, "backfillPage")
			delete(b.Cursor, "backfillAfter")
			b.More = true // The next poll picks up changes since the initial mailbox checkpoint.
		}
	}
	if b.Cursor["history"] == "" {
		return b, errors.New("Gmail did not return a history checkpoint")
	}
	records := make([]memory.Source, 0, len(ids)+len(deleted))
	for id := range ids {
		if id != "" && !deleted[id] {
			records = append(records, memory.Source{ID: id})
		}
	}
	group, fetchCtx := errgroup.WithContext(ctx)
	group.SetLimit(5)
	for i := range records {
		group.Go(func() error {
			var m GmailMessage
			id := records[i].ID
			err := g.s.ProviderRequest(fetchCtx, tok, "GET", GmailBase+"/messages/"+url.PathEscape(id)+"?format=full", nil, &m)
			if IsHTTP(err, 404) {
				records[i] = memory.Source{ID: id, Deleted: true}
				return nil
			}
			if err != nil {
				return err
			}
			src, err := NormalizeMail(m, c)
			if err != nil {
				return err
			}
			records[i] = src
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return b, err
	}
	cutoff := time.Now().AddDate(0, 0, -c.Config.HistoryDays)
	for _, s := range records {
		if s.Deleted || !s.At.Before(cutoff) {
			b.Sources = append(b.Sources, s)
		}
	}
	sort.Slice(b.Sources, func(i, j int) bool { return b.Sources[i].At.After(b.Sources[j].At) })
	for id := range deleted {
		if id != "" {
			b.Sources = append(b.Sources, memory.Source{ID: id, Deleted: true})
		}
	}
	return b, nil
}

// CalendarEvent models the Google Calendar API event resource fields used during sync and verification.
type CalendarEvent struct {
	ID, Summary, Description, Status, HTMLLink, Location, Updated, RecurringEventID, Transparency string
	Recurrence                                                                                    []string
	Start, End                                                                                    struct{ Date, DateTime, TimeZone string }
	Attendees                                                                                     []struct{ Email string }
}

// NormalizeCalendarEvent converts a CalendarEvent into a memory.Source record.
func NormalizeCalendarEvent(calendar string, e CalendarEvent) memory.Source {
	s := memory.Source{ID: calendar + ":" + e.ID, Kind: "event", Title: e.Summary, Body: strings.TrimSpace(e.Description + "\n" + e.Location), URL: e.HTMLLink,
		Meta: memory.Metadata{Calendar: calendar, State: e.Status, Thread: e.RecurringEventID, Recurrence: e.Recurrence, CalendarFree: e.Transparency == "transparent"}}
	if s.Title == "" {
		s.Title = "Calendar event"
	}
	if e.Status == "cancelled" {
		s.Title = "Cancelled calendar event"
		s.Body = ""
		s.URL = ""
	}
	s.Meta.Start = e.Start.DateTime
	if s.Meta.Start == "" {
		s.Meta.Start = e.Start.Date
	}
	s.Meta.End = e.End.DateTime
	if s.Meta.End == "" {
		s.Meta.End = e.End.Date
	}
	s.At, _ = time.Parse(time.RFC3339, s.Meta.Start)
	if s.At.IsZero() {
		s.At, _ = time.Parse("2006-01-02", s.Meta.Start)
	}
	if s.At.IsZero() {
		s.At, _ = time.Parse(time.RFC3339, e.Updated)
	}
	if s.Meta.State != "cancelled" {
		for _, p := range e.Attendees {
			s.Meta.People = append(s.Meta.People, p.Email)
		}
	}
	return s
}

func (c calendarConnector) Options(ctx context.Context, _ core.Connection, tok string) ([]SourceOption, error) {
	options := []SourceOption{}
	q := url.Values{"maxResults": {"100"}}
	for i := 0; i < 10; i++ {
		var list struct {
			Items []struct {
				ID, Summary string
				Primary     bool
			}
			NextPageToken string
		}
		if err := c.s.ProviderRequest(ctx, tok, "GET", CalendarBase+"/users/me/calendarList?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		for _, item := range list.Items {
			id := item.ID
			if item.Primary {
				id = "primary"
			}
			options = append(options, SourceOption{id, item.Summary})
		}
		if list.NextPageToken == "" {
			return options, nil
		}
		q.Set("pageToken", list.NextPageToken)
	}
	return nil, errors.New("too many calendars to list")
}

func (cc calendarConnector) Sync(ctx context.Context, c core.Connection, tok string) (SyncBatch, error) {
	b := SyncBatch{Cursor: map[string]string{}}
	selected := c.Config.Selected
	if len(selected) == 0 {
		selected = []string{"primary"}
	}
	for _, calendar := range selected {
		cursor := c.Cursor[calendar]
		start := time.Now().AddDate(0, 0, -c.Config.HistoryDays)
		q := url.Values{"maxResults": {"250"}, "singleEvents": {"false"}, "showDeleted": {"true"}}
		if cursor != "" {
			q.Set("syncToken", cursor)
		} else {
			q.Set("timeMin", start.Format(time.RFC3339))
		}
		for page := 0; page < 40; page++ {
			var list struct {
				Items                        []CalendarEvent
				NextPageToken, NextSyncToken string
			}
			err := cc.s.ProviderRequest(ctx, tok, "GET", CalendarBase+"/calendars/"+url.PathEscape(calendar)+"/events?"+q.Encode(), nil, &list)
			if IsHTTP(err, 410) && cursor != "" {
				b.Reset = append(b.Reset, calendar)
				cursor = ""
				page = -1
				q.Del("pageToken")
				q.Del("syncToken")
				q.Set("timeMin", start.Format(time.RFC3339))
				remaining := b.Sources[:0]
				for _, s := range b.Sources {
					if s.Meta.Calendar != calendar {
						remaining = append(remaining, s)
					}
				}
				b.Sources = remaining
				continue
			}
			if err != nil {
				return b, err
			}
			for _, e := range list.Items {
				b.Sources = append(b.Sources, NormalizeCalendarEvent(calendar, e))
			}
			if list.NextPageToken == "" {
				if list.NextSyncToken == "" {
					return b, errors.New("Calendar did not return a checkpoint")
				}
				b.Cursor[calendar] = list.NextSyncToken
				break
			}
			if page == 39 {
				return b, errors.New("Calendar sync page limit exceeded")
			}
			q.Set("pageToken", list.NextPageToken)
		}
	}
	return b, nil
}

// GitUser models a GitHub actor login.
type GitUser struct{ Login string }

// GitIssue models a GitHub issue or pull request returned by the REST API.
type GitIssue struct {
	Number             int
	Title, Body, State string
	HTMLURL            string `json:"html_url"`
	UpdatedAt          string `json:"updated_at"`
	Assignees          []GitUser
	PullRequest        *struct{ MergedAt *string } `json:"pull_request"`
}

// GitComment models a GitHub issue or pull request comment.
type GitComment struct {
	ID        int64
	Body      string
	HTMLURL   string `json:"html_url"`
	UpdatedAt string `json:"updated_at"`
	User      GitUser
}

// GitCommit models a GitHub repository commit entry.
type GitCommit struct {
	SHA     string
	HTMLURL string `json:"html_url"`
	Commit  struct {
		Message string
		Author  struct{ Date string }
	}
}

// NormalizeGitHubIssue converts a GitIssue into a memory.Source record.
func NormalizeGitHubIssue(repo, account string, item GitIssue) memory.Source {
	number := strconv.Itoa(item.Number)
	at, _ := time.Parse(time.RFC3339, item.UpdatedAt)
	s := memory.Source{ID: repo + "#" + number, Kind: "issue", Title: item.Title, Body: item.Body, URL: item.HTMLURL, At: at, Meta: memory.Metadata{Repository: repo, Number: number, State: item.State}}
	for _, p := range item.Assignees {
		if strings.EqualFold(p.Login, account) {
			s.Meta.Assigned = true
		}
		s.Meta.People = append(s.Meta.People, "github:"+p.Login)
	}
	return s
}

// NormalizeGitHubComment converts a GitComment into a memory.Source record.
func NormalizeGitHubComment(repo, collectionPath, label string, comment GitComment) memory.Source {
	at, _ := time.Parse(time.RFC3339, comment.UpdatedAt)
	var people []string
	if comment.User.Login != "" {
		people = []string{"github:" + comment.User.Login}
	}
	return memory.Source{
		ID: fmt.Sprintf("%s:%s:%d", repo, collectionPath, comment.ID), Kind: "comment", Title: repo + " " + label,
		Body: comment.Body, URL: comment.HTMLURL, At: at, Meta: memory.Metadata{Repository: repo, People: people},
	}
}

func (g githubConnector) Options(ctx context.Context, _ core.Connection, tok string) ([]SourceOption, error) {
	options := []SourceOption{}
	for page := 1; page <= 10; page++ {
		var list struct{ Installations []struct{ ID int } }
		if err := g.s.ProviderRequest(ctx, tok, "GET", fmt.Sprintf("%s/user/installations?per_page=100&page=%d", GHBase, page), nil, &list); err != nil {
			return nil, err
		}
		for _, inst := range list.Installations {
			for n := 1; n <= 15; n++ {
				var repositories struct {
					Repositories []struct {
						FullName string `json:"full_name"`
					}
				}
				if err := g.s.ProviderRequest(ctx, tok, "GET", fmt.Sprintf("%s/user/installations/%d/repositories?per_page=100&page=%d", GHBase, inst.ID, n), nil, &repositories); err != nil {
					return nil, err
				}
				for _, repo := range repositories.Repositories {
					options = append(options, SourceOption{strings.ToLower(repo.FullName), repo.FullName})
				}
				if len(repositories.Repositories) < 100 {
					break
				}
				if n == 15 {
					return nil, errors.New("GitHub repository list limit exceeded")
				}
			}
		}
		if len(list.Installations) < 100 {
			return options, nil
		}
	}
	return nil, errors.New("GitHub installation list limit exceeded")
}

func (g githubConnector) Sync(ctx context.Context, c core.Connection, tok string) (SyncBatch, error) {
	b := SyncBatch{Cursor: map[string]string{}}
	for k, v := range c.Cursor {
		b.Cursor[k] = v
	}
	for _, repo := range c.Config.Selected {
		if !core.ValidRepo(repo) {
			return b, errors.New("invalid GitHub repository")
		}
		root := GHBase + "/repos/" + repo
		started := time.Now().UTC()
		var info struct {
			FullName    string `json:"full_name"`
			Description string
			HTMLURL     string `json:"html_url"`
			UpdatedAt   string `json:"updated_at"`
		}
		etag, changed, err := g.s.ConditionalGet(ctx, tok, root, c.Cursor["etag:"+repo], &info)
		if IsHTTP(err, 404) || IsHTTP(err, 403) && !RateLimited(err) {
			b.Reset = append(b.Reset, repo)
			delete(b.Cursor, repo)
			delete(b.Cursor, "etag:"+repo)
			continue
		}
		if err != nil {
			return b, err
		}
		if changed {
			updated, _ := time.Parse(time.RFC3339, info.UpdatedAt)
			b.Sources = append(b.Sources, memory.Source{ID: repo + ":repo", Kind: "repository", Title: info.FullName, Body: info.Description, URL: info.HTMLURL, At: updated, Meta: memory.Metadata{Repository: repo}})
		}
		b.Cursor["etag:"+repo] = etag
		since := c.Cursor[repo]
		if since == "" {
			since = started.AddDate(0, 0, -c.Config.HistoryDays).Format(time.RFC3339)
		}
		q := url.Values{"state": {"all"}, "since": {since}, "per_page": {"50"}, "sort": {"updated"}, "direction": {"asc"}}
		for page := 1; page <= 20; page++ {
			q.Set("page", strconv.Itoa(page))
			var items []GitIssue
			if err := g.s.ProviderRequest(ctx, tok, "GET", root+"/issues?"+q.Encode(), nil, &items); err != nil {
				return b, err
			}
			for _, item := range items {
				s := NormalizeGitHubIssue(repo, c.Account, item)
				if item.PullRequest != nil {
					number := s.Meta.Number
					s.Kind = "pull"
					if item.State == "open" {
						var pr struct {
							RequestedReviewers []GitUser `json:"requested_reviewers"`
						}
						if err := g.s.ProviderRequest(ctx, tok, "GET", root+"/pulls/"+number, nil, &pr); err != nil {
							return b, err
						}
						for _, reviewer := range pr.RequestedReviewers {
							if strings.EqualFold(reviewer.Login, c.Account) {
								s.Meta.Review = true
							}
						}
					}
				}
				b.Sources = append(b.Sources, s)
			}
			if len(items) < 50 {
				break
			}
			if page == 20 {
				return b, errors.New("GitHub issue sync page limit exceeded")
			}
		}
		for _, collection := range []struct{ path, label string }{{"/issues/comments", "discussion"}, {"/pulls/comments", "review comment"}} {
			comments, err := gitPages[GitComment](ctx, g.s, tok, root+collection.path, url.Values{"sort": {"updated"}, "direction": {"desc"}, "since": {since}})
			if err != nil {
				return b, err
			}
			for _, comment := range comments {
				b.Sources = append(b.Sources, NormalizeGitHubComment(repo, collection.path, collection.label, comment))
			}
		}
		commits, err := gitPages[GitCommit](ctx, g.s, tok, root+"/commits", url.Values{"since": {since}})
		if err != nil && !IsHTTP(err, 409) {
			return b, err
		}
		for _, commit := range commits {
			title, _, _ := strings.Cut(commit.Commit.Message, "\n")
			at, _ := time.Parse(time.RFC3339, commit.Commit.Author.Date)
			b.Sources = append(b.Sources, memory.Source{ID: repo + ":commit:" + commit.SHA, Kind: "commit", Title: title, Body: commit.Commit.Message, URL: commit.HTMLURL, At: at, Meta: memory.Metadata{Repository: repo}})
		}
		// One-second overlap accounts for rounded provider timestamps.
		b.Cursor[repo] = started.Add(-time.Second).Format(time.RFC3339)
	}
	return b, nil
}

func gitPages[T any](ctx context.Context, s *Service, tok, endpoint string, q url.Values) ([]T, error) {
	q.Set("per_page", "100")
	var values []T
	for n := 1; n <= 20; n++ {
		q.Set("page", strconv.Itoa(n))
		var page []T
		if err := s.ProviderRequest(ctx, tok, "GET", endpoint+"?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		values = append(values, page...)
		if len(page) < 100 {
			return values, nil
		}
	}
	return nil, errors.New("GitHub sync page limit exceeded")
}
