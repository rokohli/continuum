package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"golang.org/x/sync/errgroup"
	"html"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const gmailBase = "https://gmail.googleapis.com/gmail/v1/users/me"
const calendarBase = "https://www.googleapis.com/calendar/v3"
const ghBase = "https://api.github.com"

type syncBatch struct {
	Sources []source
	Cursor  map[string]string
	Reset   []string
	More    bool
	Warning string
}
type connector interface {
	sync(context.Context, connection, string) (syncBatch, error)
	options(context.Context, connection, string) ([]sourceOption, error)
}
type gmailConnector struct{ a *app }
type githubConnector struct{ a *app }
type calendarConnector struct{ a *app }
type sourceOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a *app) connector(provider string) connector {
	switch provider {
	case "files":
		return filesConnector{}
	case "gmail":
		return gmailConnector{a}
	case "github":
		return githubConnector{a}
	case "calendar":
		return calendarConnector{a}
	default:
		return nil
	}
}
func (a *app) connectionOptions(w http.ResponseWriter, r *http.Request) {
	c, err := a.loadConnection(r.Context(), uid(r), sqlID(r))
	if err != nil || c.Provider == "files" || a.connector(c.Provider) == nil {
		fail(w, 404, "Connection unavailable")
		return
	}
	tok, err := a.access(r.Context(), c)
	if err != nil {
		fail(w, 409, "Reconnect this provider")
		return
	}
	options, err := a.connector(c.Provider).options(r.Context(), c, tok)
	if err != nil {
		fail(w, 502, "Could not list authorized sources")
		return
	}
	encode(w, 200, options)
}
func (g gmailConnector) options(context.Context, connection, string) ([]sourceOption, error) {
	return []sourceOption{}, nil
}

type gmailHeader struct{ Name, Value string }
type gmailPart struct {
	MimeType, Filename string
	Headers            []gmailHeader
	Body               struct {
		Data, AttachmentId string
		Size               int
	}
	Parts []gmailPart
}
type gmailMessage struct {
	Id, ThreadId, InternalDate, Snippet string
	LabelIds                            []string
	Payload                             gmailPart
}

var tagRE = regexp.MustCompile(`(?s)<[^>]+>`)
var htmlInvisible = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>`)
var htmlMailQuote = regexp.MustCompile(`(?i)<blockquote\b|<(?:div|span)\b[^>]*\bclass\s*=\s*["'][^"']*\bgmail_quote\b`)
var noReplyMailbox = regexp.MustCompile(`(?i)^(?:no[-_.]?reply|do[-_.]?not[-_.]?reply)(?:[+._-].*)?@`)

func mimeBody(p gmailPart) (string, []string) {
	if p.Filename != "" || p.Body.AttachmentId != "" {
		name := p.Filename
		if name == "" {
			name = p.MimeType
		}
		return "", []string{truncate(name, 250)}
	}
	var body string
	var attachments []string
	if len(p.Parts) > 0 {
		for _, child := range p.Parts {
			text, files := mimeBody(child)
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

func normalizeMail(m gmailMessage, c connection) (source, error) {
	for _, label := range m.LabelIds {
		if label == "DRAFT" || label == "SPAM" || label == "TRASH" {
			return source{ID: m.Id, Deleted: true}, nil
		}
	}
	epoch, err := strconv.ParseInt(m.InternalDate, 10, 64)
	if err != nil {
		return source{}, errors.New("invalid Gmail timestamp")
	}
	headers := map[string]string{}
	for _, h := range m.Payload.Headers {
		headers[strings.ToLower(h.Name)] = h.Value
	}
	body, attachments := mimeBody(m.Payload)
	if body == "" {
		body = html.UnescapeString(m.Snippet)
	}
	s := source{ID: m.Id, Kind: "mail", Title: headers["subject"], Body: body, URL: "https://mail.google.com/mail/u/" + url.PathEscape(c.Account) + "/#all/" + url.PathEscape(m.ThreadId), At: time.UnixMilli(epoch).UTC()}
	if s.Title == "" {
		s.Title = "Email without subject"
	}
	s.Meta = metadata{Thread: m.ThreadId, From: headers["from"], To: headers["to"], MessageID: headers["message-id"], Attachments: attachments}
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

func (g gmailConnector) sync(ctx context.Context, c connection, tok string) (syncBatch, error) {
	b := syncBatch{Cursor: map[string]string{}}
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
		err := g.a.providerRequest(ctx, tok, "GET", gmailBase+"/history?"+q.Encode(), nil, &result)
		if isHTTP(err, 404) || isHTTP(err, 400) && b.Cursor["historyPage"] != "" {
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
			if err := g.a.providerRequest(ctx, tok, "GET", gmailBase+"/profile", nil, &profile); err != nil {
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
		err := g.a.providerRequest(ctx, tok, "GET", gmailBase+"/messages?"+q.Encode(), nil, &result)
		if isHTTP(err, 400) && q.Has("pageToken") {
			q.Del("pageToken")
			err = g.a.providerRequest(ctx, tok, "GET", gmailBase+"/messages?"+q.Encode(), nil, &result)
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
	records := make([]source, 0, len(ids)+len(deleted))
	for id := range ids {
		if id != "" && !deleted[id] {
			records = append(records, source{ID: id})
		}
	}
	group, fetchCtx := errgroup.WithContext(ctx)
	group.SetLimit(5)
	for i := range records {
		group.Go(func() error {
			var m gmailMessage
			id := records[i].ID
			err := g.a.providerRequest(fetchCtx, tok, "GET", gmailBase+"/messages/"+url.PathEscape(id)+"?format=full", nil, &m)
			if isHTTP(err, 404) {
				records[i] = source{ID: id, Deleted: true}
				return nil
			}
			if err != nil {
				return err
			}
			s, err := normalizeMail(m, c)
			if err != nil {
				return err
			}
			records[i] = s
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
			b.Sources = append(b.Sources, source{ID: id, Deleted: true})
		}
	}
	return b, nil
}

func normalizeCalendarEvent(calendar string, e calendarEvent) source {
	s := source{ID: calendar + ":" + e.ID, Kind: "event", Title: e.Summary, Body: strings.TrimSpace(e.Description + "\n" + e.Location), URL: e.HTMLLink,
		Meta: metadata{Calendar: calendar, State: e.Status, Thread: e.RecurringEventID, Recurrence: e.Recurrence, CalendarFree: e.Transparency == "transparent"}}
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

type calendarEvent struct {
	ID, Summary, Description, Status, HTMLLink, Location, Updated, RecurringEventID, Transparency string
	Recurrence                                                                                    []string
	Start, End                                                                                    struct{ Date, DateTime, TimeZone string }
	Attendees                                                                                     []struct{ Email string }
}

func (c calendarConnector) options(ctx context.Context, _ connection, tok string) ([]sourceOption, error) {
	options := []sourceOption{}
	q := url.Values{"maxResults": {"100"}}
	for i := 0; i < 10; i++ {
		var list struct {
			Items []struct {
				ID, Summary string
				Primary     bool
			}
			NextPageToken string
		}
		if err := c.a.providerRequest(ctx, tok, "GET", calendarBase+"/users/me/calendarList?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		for _, item := range list.Items {
			id := item.ID
			if item.Primary {
				id = "primary"
			}
			options = append(options, sourceOption{id, item.Summary})
		}
		if list.NextPageToken == "" {
			return options, nil
		}
		q.Set("pageToken", list.NextPageToken)
	}
	return nil, errors.New("too many calendars to list")
}

func (cc calendarConnector) sync(ctx context.Context, c connection, tok string) (syncBatch, error) {
	b := syncBatch{Cursor: map[string]string{}}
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
				Items                        []calendarEvent
				NextPageToken, NextSyncToken string
			}
			err := cc.a.providerRequest(ctx, tok, "GET", calendarBase+"/calendars/"+url.PathEscape(calendar)+"/events?"+q.Encode(), nil, &list)
			if isHTTP(err, 410) && cursor != "" {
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
				b.Sources = append(b.Sources, normalizeCalendarEvent(calendar, e))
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

func normalizeGitHubIssue(repo, account string, item gitIssue) source {
	number := strconv.Itoa(item.Number)
	at, _ := time.Parse(time.RFC3339, item.UpdatedAt)
	s := source{ID: repo + "#" + number, Kind: "issue", Title: item.Title, Body: item.Body, URL: item.HTMLURL, At: at, Meta: metadata{Repository: repo, Number: number, State: item.State}}
	for _, p := range item.Assignees {
		if strings.EqualFold(p.Login, account) {
			s.Meta.Assigned = true
		}
		s.Meta.People = append(s.Meta.People, "github:"+p.Login)
	}
	return s
}

func normalizeGitHubComment(repo, collectionPath, label string, comment gitComment) source {
	at, _ := time.Parse(time.RFC3339, comment.UpdatedAt)
	var people []string
	if comment.User.Login != "" {
		people = []string{"github:" + comment.User.Login}
	}
	return source{
		ID: fmt.Sprintf("%s:%s:%d", repo, collectionPath, comment.ID), Kind: "comment", Title: repo + " " + label,
		Body: comment.Body, URL: comment.HTMLURL, At: at, Meta: metadata{Repository: repo, People: people},
	}
}

type gitUser struct{ Login string }
type gitIssue struct {
	Number             int
	Title, Body, State string
	HTMLURL            string `json:"html_url"`
	UpdatedAt          string `json:"updated_at"`
	Assignees          []gitUser
	PullRequest        *struct{ MergedAt *string } `json:"pull_request"`
}

func (g githubConnector) options(ctx context.Context, _ connection, tok string) ([]sourceOption, error) {
	options := []sourceOption{}
	for page := 1; page <= 10; page++ {
		var list struct{ Installations []struct{ ID int } }
		if err := g.a.providerRequest(ctx, tok, "GET", fmt.Sprintf("%s/user/installations?per_page=100&page=%d", ghBase, page), nil, &list); err != nil {
			return nil, err
		}
		for _, inst := range list.Installations {
			for n := 1; n <= 15; n++ {
				var repositories struct {
					Repositories []struct {
						FullName string `json:"full_name"`
					}
				}
				if err := g.a.providerRequest(ctx, tok, "GET", fmt.Sprintf("%s/user/installations/%d/repositories?per_page=100&page=%d", ghBase, inst.ID, n), nil, &repositories); err != nil {
					return nil, err
				}
				for _, repo := range repositories.Repositories {
					options = append(options, sourceOption{strings.ToLower(repo.FullName), repo.FullName})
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

func (g githubConnector) sync(ctx context.Context, c connection, tok string) (syncBatch, error) {
	b := syncBatch{Cursor: map[string]string{}}
	for k, v := range c.Cursor {
		b.Cursor[k] = v
	}
	for _, repo := range c.Config.Selected {
		if !validRepo(repo) {
			return b, errors.New("invalid GitHub repository")
		}
		root := ghBase + "/repos/" + repo
		started := time.Now().UTC()
		var info struct {
			FullName    string `json:"full_name"`
			Description string
			HTMLURL     string `json:"html_url"`
			UpdatedAt   string `json:"updated_at"`
		}
		etag, changed, err := g.a.conditionalGet(ctx, tok, root, c.Cursor["etag:"+repo], &info)
		if isHTTP(err, 404) || isHTTP(err, 403) && !rateLimited(err) {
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
			b.Sources = append(b.Sources, source{ID: repo + ":repo", Kind: "repository", Title: info.FullName, Body: info.Description, URL: info.HTMLURL, At: updated, Meta: metadata{Repository: repo}})
		}
		b.Cursor["etag:"+repo] = etag
		since := c.Cursor[repo]
		if since == "" {
			since = started.AddDate(0, 0, -c.Config.HistoryDays).Format(time.RFC3339)
		}
		q := url.Values{"state": {"all"}, "since": {since}, "per_page": {"50"}, "sort": {"updated"}, "direction": {"asc"}}
		for page := 1; page <= 20; page++ {
			q.Set("page", strconv.Itoa(page))
			var items []gitIssue
			if err := g.a.providerRequest(ctx, tok, "GET", root+"/issues?"+q.Encode(), nil, &items); err != nil {
				return b, err
			}
			for _, item := range items {
				s := normalizeGitHubIssue(repo, c.Account, item)
				if item.PullRequest != nil {
					number := s.Meta.Number
					s.Kind = "pull"
					if item.State == "open" {
						var pr struct {
							RequestedReviewers []gitUser `json:"requested_reviewers"`
						}
						if err := g.a.providerRequest(ctx, tok, "GET", root+"/pulls/"+number, nil, &pr); err != nil {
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
			comments, err := gitPages[gitComment](ctx, g.a, tok, root+collection.path, url.Values{"sort": {"updated"}, "direction": {"desc"}, "since": {since}})
			if err != nil {
				return b, err
			}
			for _, comment := range comments {
				b.Sources = append(b.Sources, normalizeGitHubComment(repo, collection.path, collection.label, comment))
			}
		}
		commits, err := gitPages[gitCommit](ctx, g.a, tok, root+"/commits", url.Values{"since": {since}})
		if err != nil && !isHTTP(err, 409) {
			return b, err
		}
		for _, commit := range commits {
			title, _, _ := strings.Cut(commit.Commit.Message, "\n")
			at, _ := time.Parse(time.RFC3339, commit.Commit.Author.Date)
			b.Sources = append(b.Sources, source{ID: repo + ":commit:" + commit.SHA, Kind: "commit", Title: title, Body: commit.Commit.Message, URL: commit.HTMLURL, At: at, Meta: metadata{Repository: repo}})
		}
		// One-second overlap accounts for rounded provider timestamps.
		b.Cursor[repo] = started.Add(-time.Second).Format(time.RFC3339)
	}
	return b, nil
}

type gitComment struct {
	ID        int64
	Body      string
	HTMLURL   string `json:"html_url"`
	UpdatedAt string `json:"updated_at"`
	User      gitUser
}
type gitCommit struct {
	SHA     string
	HTMLURL string `json:"html_url"`
	Commit  struct {
		Message string
		Author  struct{ Date string }
	}
}

func gitPages[T any](ctx context.Context, a *app, tok, endpoint string, q url.Values) ([]T, error) {
	q.Set("per_page", "100")
	var values []T
	for n := 1; n <= 20; n++ {
		q.Set("page", strconv.Itoa(n))
		var page []T
		if err := a.providerRequest(ctx, tok, "GET", endpoint+"?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		values = append(values, page...)
		if len(page) < 100 {
			return values, nil
		}
	}
	return nil, errors.New("GitHub sync page limit exceeded")
}

func rateLimited(err error) bool {
	var upstream upstreamError
	return errors.As(err, &upstream) && !upstream.retryAt.IsZero()
}
