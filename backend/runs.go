package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

type settingsAction struct {
	Timezone          string        `json:"timezone,omitempty"`
	WeekdayHours      *weekdayHours `json:"weekdayHours,omitempty"`
	ResetWeekdayHours bool          `json:"resetWeekdayHours,omitempty"`
	SyncMinutes       int           `json:"syncMinutes,omitempty"`
	RetentionDays     int           `json:"retentionDays,omitempty"`
	CodingMinutes     int           `json:"codingMinutes,omitempty"`
	CodingProvider    string        `json:"codingProvider,omitempty"`
}

type action struct {
	Status         string          `json:"status,omitempty"`
	To             string          `json:"to,omitempty"`
	Subject        string          `json:"subject,omitempty"`
	Body           string          `json:"body,omitempty"`
	Title          string          `json:"title,omitempty"`
	Repository     string          `json:"repository,omitempty"`
	Number         string          `json:"number,omitempty"`
	Thread         string          `json:"thread,omitempty"`
	ReplyTo        string          `json:"replyTo,omitempty"`
	Calendar       string          `json:"calendar,omitempty"`
	EventID        string          `json:"eventId,omitempty"`
	Start          string          `json:"start,omitempty"`
	End            string          `json:"end,omitempty"`
	Timezone       string          `json:"timezone,omitempty"`
	Attendees      []string        `json:"attendees,omitempty"`
	Agent          string          `json:"agent,omitempty"`
	Model          string          `json:"model,omitempty"`
	WireModel      string          `json:"wireModel,omitempty"`
	FallbackAgent  string          `json:"fallbackAgent,omitempty"`
	FallbackModel  string          `json:"fallbackModel,omitempty"`
	ProjectContext string          `json:"projectContext,omitempty"`
	Intent         string          `json:"intent,omitempty"`
	Prompt         string          `json:"prompt,omitempty"`
	Base           string          `json:"base,omitempty"`
	Minutes        int             `json:"minutes,omitempty"`
	Expected       string          `json:"expected,omitempty"`
	SourceRunID    string          `json:"sourceRunId,omitempty"`
	ArtifactDigest string          `json:"artifactDigest,omitempty"`
	ArtifactBytes  int             `json:"artifactBytes,omitempty"`
	ArtifactFiles  []string        `json:"artifactFiles,omitempty"`
	File           *fileAction     `json:"file,omitempty"`
	Settings       *settingsAction `json:"settings,omitempty"`

	RepositoryID      int64 `json:"repositoryId,omitempty"`
	RepositoryOwnerID int64 `json:"repositoryOwnerId,omitempty"`
}
type runRecord struct {
	ID, Owner, Task, Connection, Tool, State, Hash, Ref string
	Payload                                             action
	Expires, Started                                    time.Time
	Workflow, ReviewedAccount                           string
	CheckCodingReceipt, Automatic                       bool
}
type toolSpec struct{ provider, scope, description string }

var toolRegistry = map[string]toolSpec{
	"task.update":     {"", "", "Update one local task"},
	"settings.update": {"", "", "Update safe Continuum preferences"},
	"email.draft":     {"gmail", gmailCompose, "Save one draft in Gmail"},
	"email.send":      {"gmail", gmailSend, "Send one email"},
	"calendar.create":     {"calendar", calendarWrite, "Create one event and notify listed attendees"},
	"calendar.update":     {"calendar", calendarWrite, "Reschedule or update one Calendar event"},
	"calendar.delete":     {"calendar", calendarWrite, "Delete one Calendar event"},
	"github.issue":        {"github", "", "Create one GitHub issue"},
	"github.issue.update": {"github", "", "Update or close one GitHub issue"},
	"github.comment":      {"github", "", "Post one GitHub comment"},
	"coding.run":          {"", "", "Delegate a technical task to the selected coding agent"},
	"coding.apply":        {"", "", "Apply a verified coding patch to the approved target repository"},
	"file.create":         {"files", "", "Create a text document"},
	"file.edit":       {"files", "", "Apply reviewed text edits"},
	"file.replace":    {"files", "", "Replace a text document"},
	"file.rename":     {"files", "", "Rename a text document"},
	"file.move":       {"files", "", "Move a text document"},
	"file.mkdir":      {"files", "", "Create a directory"},
	"file.restore":    {"files", "", "Restore a previous document version"},
}
var issueNumber = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
var messageID = regexp.MustCompile(`^<[a-zA-Z0-9._%+=/-]+@[a-zA-Z0-9.-]+>$`)
var shaRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)
var memorySourceURLRE = regexp.MustCompile(`^/\?view=memory&(?:source|conversation)=[0-9a-f-]{36}$`)
var markdownLinkTargetRE = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
var unsafeURISchemeRE = regexp.MustCompile(`(?i)(?:^|[\s(<"'])((?:javascript|vbscript|data|blob|file|about|chrome|view-source)\s*:)`)

var allowedExternalLinkHosts = map[string]bool{
	"github.com":          true,
	"mail.google.com":     true,
	"www.google.com":      true,
	"calendar.google.com": true,
}

var dangerousRefSchemes = map[string]bool{
	"javascript": true, "vbscript": true, "data": true, "file": true, "blob": true,
	"about": true, "chrome": true, "view-source": true, "jar": true, "php": true,
	"phar": true, "ftp": true, "ldap": true, "ldaps": true, "smb": true,
	"ssh": true, "telnet": true, "gopher": true, "ms-msdt": true, "intent": true,
}

var allowedRefPrefixes = map[string]bool{
	"commit": true, "run": true, "base": true, "model": true, "artifact": true,
	"issue": true, "pr": true, "pull": true, "branch": true, "tag": true,
	"task": true, "source": true, "workflow": true, "tests_provenance": true, "sha256": true,
}

func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

func isUnsafeControlRune(r rune, allowNewlineTab bool) bool {
	if isBidiControl(r) {
		return true
	}
	if allowNewlineTab && (r == '\n' || r == '\r' || r == '\t') {
		return false
	}
	return unicode.IsControl(r)
}

func hasControlOrBidi(allowNewlineTab bool, values ...string) bool {
	for _, v := range values {
		if strings.ContainsFunc(v, func(r rune) bool { return isUnsafeControlRune(r, allowNewlineTab) }) {
			return true
		}
	}
	return false
}

func sanitizeUntrustedText(s string, allowNewlineTab bool) string {
	if !hasControlOrBidi(allowNewlineTab, s) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isUnsafeControlRune(r, allowNewlineTab) {
			return -1
		}
		return r
	}, s)
}

// sanitizeDisplayURL restricts clickable external URLs to known provider HTTPS origins and internal Memory routes.
func sanitizeDisplayURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 || hasControlOrBidi(false, trimmed) {
		return ""
	}
	if memorySourceURLRE.MatchString(trimmed) {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if !allowedExternalLinkHosts[host] {
		return ""
	}
	return u.String()
}

func containsUnsafeURI(text string) bool {
	if unsafeURISchemeRE.MatchString(text) {
		return true
	}
	for _, match := range markdownLinkTargetRE.FindAllStringSubmatch(text, -1) {
		target := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return -1
			}
			return r
		}, match[1])
		lower := strings.ToLower(target)
		if prefix, _, ok := strings.Cut(lower, ":"); ok && dangerousRefSchemes[prefix] {
			return true
		}
	}
	return false
}

func validArtifactPath(item string) bool {
	if item == "" || item == "." || len(item) > 512 || hasControlOrBidi(false, item) {
		return false
	}
	if strings.HasPrefix(item, "~") || strings.ContainsAny(item, `\:`) || !fs.ValidPath(item) {
		return false
	}
	return true
}

func validAgentRef(item string) bool {
	if item == "" || len(item) > 512 || hasControlOrBidi(false, item) {
		return false
	}
	if strings.HasPrefix(item, "/") || strings.HasPrefix(item, "~") || strings.ContainsRune(item, '\\') {
		return false
	}
	if strings.Contains(item, "://") {
		u, err := url.Parse(item)
		if err != nil || u.User != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
			return false
		}
		return true
	}
	for _, seg := range strings.Split(item, "/") {
		if seg == ".." {
			return false
		}
	}
	if prefix, rest, ok := strings.Cut(item, ":"); ok {
		normalized := strings.ToLower(strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return -1
			}
			return r
		}, prefix))
		if dangerousRefSchemes[normalized] || strings.TrimSpace(rest) == "" {
			return false
		}
		if allowedRefPrefixes[normalized] {
			return !strings.Contains(rest, "..")
		}
		return validArtifactPath(prefix)
	}
	return true
}

func (a *app) auditSecurityFailure(ctx context.Context, owner, event string) {
	if a == nil || a.db == nil || !uuidRE.MatchString(owner) {
		return
	}
	clean := truncate(strings.TrimSpace(sanitizeUntrustedText(event, false)), 240)
	if clean == "" {
		return
	}
	_, _ = a.db.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, clean)
}

func safeMailbox(addr string) bool {
	parsed, err := mail.ParseAddress(addr)
	return err == nil && len(addr) <= 254 && parsed.Address == addr && !strings.ContainsAny(addr, "\r\n\x00")
}
func calendarTimesUsable(p action) bool {
	start, err := time.Parse(time.RFC3339, p.Start)
	if err != nil || !start.After(time.Now()) {
		return false
	}
	end, err := time.Parse(time.RFC3339, p.End)
	if err != nil || !end.After(start) || end.Sub(start) > 24*time.Hour {
		return false
	}
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil || loc == time.Local {
		return false
	}
	_, startOffset := start.Zone()
	_, expectedStart := start.In(loc).Zone()
	_, endOffset := end.Zone()
	_, expectedEnd := end.In(loc).Zone()
	return startOffset == expectedStart && endOffset == expectedEnd
}

func validateCalendarFields(p action, requireFutureStart bool) bool {
	start, e1 := time.Parse(time.RFC3339, p.Start)
	end, e2 := time.Parse(time.RFC3339, p.End)
	loc, e3 := time.LoadLocation(p.Timezone)
	if e1 != nil || e2 != nil || e3 != nil || loc == time.Local || !end.After(start) || end.Sub(start) > 24*time.Hour ||
		(requireFutureStart && !start.After(time.Now())) || (!requireFutureStart && !end.After(time.Now())) ||
		p.Title == "" || len(p.Attendees) > 20 || len(p.Calendar) > 240 || hasControlOrBidi(false, p.Title, p.Calendar) {
		return false
	}
	_, startOffset := start.Zone()
	_, expectedStart := start.In(loc).Zone()
	_, endOffset := end.Zone()
	_, expectedEnd := end.In(loc).Zone()
	if startOffset != expectedStart || endOffset != expectedEnd {
		return false
	}
	for _, email := range p.Attendees {
		if !safeMailbox(email) {
			return false
		}
	}
	return true
}

func validateAction(tool string, p action) bool {
	if len(p.Body) > 16000 || len(p.Title) > 240 || len(p.Subject) > 240 ||
		hasControlOrBidi(false, p.Title, p.Subject, p.To, p.Repository, p.Calendar, p.EventID, p.Thread) ||
		hasControlOrBidi(true, p.Body, p.Prompt) {
		return false
	}
	for _, af := range p.ArtifactFiles {
		if !validArtifactPath(af) {
			return false
		}
	}
	switch tool {
	case "task.update":
		return validStatus(p.Status) && p.Status != "suggested" && len(strings.TrimSpace(p.Body)) > 0
	case "email.draft", "email.send":
		return safeMailbox(p.To) && strings.TrimSpace(p.Subject) != "" && strings.TrimSpace(p.Body) != "" && (p.ReplyTo == "" || messageID.MatchString(p.ReplyTo)) && len(p.Thread) <= 100
	case "github.issue":
		return validRepo(p.Repository) && p.Title != "" && p.Body != ""
	case "github.issue.update":
		return validRepo(p.Repository) && issueNumber.MatchString(p.Number) &&
			(p.Status == "" || p.Status == "open" || p.Status == "closed") &&
			(p.Status != "" || strings.TrimSpace(p.Title) != "" || strings.TrimSpace(p.Body) != "")
	case "github.comment":
		return validRepo(p.Repository) && issueNumber.MatchString(p.Number) && p.Body != ""
	case "calendar.create":
		return validateCalendarFields(p, true)
	case "calendar.update":
		return len(p.Calendar) > 0 && len(p.EventID) > 0 && len(p.EventID) <= 240 &&
			!strings.ContainsAny(p.EventID, "/?# \t\r\n\x00") && validateCalendarFields(p, false)
	case "calendar.delete":
		return strings.TrimSpace(p.Title) != "" && len(p.Calendar) > 0 && len(p.Calendar) <= 240 && len(p.EventID) > 0 && len(p.EventID) <= 240 && !strings.ContainsAny(p.EventID, "/?# \t\r\n\x00")
	case "coding.run":
		return validRepo(p.Repository) && (codingProvider(p.Agent) || p.Agent == "auto") && (p.Intent == "coding" || p.Intent == "review" || p.Intent == "triage") && len(p.Prompt) > 0 && len(p.Prompt) <= 12000 && (p.Base == "" || shaRE.MatchString(p.Base)) && (p.SourceRunID == "" || uuidRE.MatchString(p.SourceRunID)) && (p.ArtifactDigest == "" || sha256RE.MatchString(p.ArtifactDigest)) && p.ArtifactBytes >= 0 && p.ArtifactBytes < 500000 && p.Minutes > 0 && p.Minutes <= 30
	case "coding.apply":
		return validRepo(p.Repository) && uuidRE.MatchString(p.SourceRunID) && (p.Base == "" || shaRE.MatchString(p.Base)) && (p.ArtifactDigest == "" || sha256RE.MatchString(p.ArtifactDigest)) && p.ArtifactBytes >= 0 && p.ArtifactBytes < 500000 && p.Minutes > 0 && p.Minutes <= 30
	case "settings.update":
		s := p.Settings
		if s == nil || (s.Timezone == "" && s.WeekdayHours == nil && !s.ResetWeekdayHours && s.SyncMinutes == 0 && s.RetentionDays == 0 && s.CodingMinutes == 0 && s.CodingProvider == "") {
			return false
		}
		if s.ResetWeekdayHours && s.WeekdayHours != nil {
			return false
		}
		if s.Timezone != "" {
			loc, err := time.LoadLocation(s.Timezone)
			if err != nil || loc == time.Local || s.Timezone == "Local" {
				return false
			}
		}
		if s.WeekdayHours != nil {
			if _, _, ok := s.WeekdayHours.clocks(); !ok {
				return false
			}
		}
		if s.SyncMinutes != 0 && (s.SyncMinutes < 5 || s.SyncMinutes > 1440) {
			return false
		}
		if s.RetentionDays != 0 && (s.RetentionDays < 7 || s.RetentionDays > 3650) {
			return false
		}
		if s.CodingMinutes != 0 && (s.CodingMinutes < 1 || s.CodingMinutes > 30) {
			return false
		}
		if s.CodingProvider != "" && !(codingProvider(s.CodingProvider) || s.CodingProvider == "auto") {
			return false
		}
		return true
	}
	return false
}
func codingProvider(name string) bool {
	return name == "codex" || name == "claude" || name == "grok" || name == "antigravity"
}

type runInput struct {
	Task, Tool, Connection, ParentRun, SourceHash string
	Payload                                       action
	Preview, StartWork                            bool
}

type runPreviewResult struct {
	Tool        string `json:"tool"`
	Payload     action `json:"payload"`
	Connection  string `json:"connection"`
	SourceHash  string `json:"sourceHash"`
	Description string `json:"description"`
	Demo        bool   `json:"demo"`
}

type planRunResult struct {
	Preview  *runPreviewResult
	Prepared preparedRecordResult
}

func (a *app) planRun(w http.ResponseWriter, r *http.Request) {
	var req runInput
	if !decode(w, r, &req) {
		return
	}
	res, svcErr := a.PlanRun(r.Context(), uid(r), req)
	if svcErr != nil {
		writeServiceError(w, svcErr)
		return
	}
	if res.Preview != nil {
		encode(w, 200, res.Preview)
		return
	}
	encode(w, 201, res.Prepared)
}

func (a *app) PlanRun(ctx context.Context, owner string, req runInput) (planRunResult, *serviceError) {
	if isComputerUseTool(req.Tool) {
		a.auditSecurityFailure(ctx, owner, "Blocked un-gated computer-use run proposal: "+redactComputerUseText(req.Tool))
		return planRunResult{}, svcFail(403, "Browser and desktop automation tools are disabled by the computer-use security gate")
	}
	if fileActionKind(req.Tool) || req.Payload.File != nil {
		return planRunResult{}, svcFail(400, "Propose file actions in Personal Actions")
	}
	p := req.Payload
	var t taskInput
	var id, tool string
	var origin, sourceHash string
	var s source
	var report, reportRepo string
	var reportOutcome []byte
	if req.ParentRun != "" {
		if (req.Tool != "github.comment" && req.Tool != "coding.run" && req.Tool != "coding.apply") || !uuidRE.MatchString(req.ParentRun) {
			return planRunResult{}, svcFail(400, "Invalid coding report request")
		}
		var linkedTask string
		err := a.db.QueryRow(ctx, `SELECT coalesce(task::text,''),coalesce(payload->>'repository',''),coalesce(outcome->>'summary',''),outcome
   FROM runs WHERE owner=$1 AND id=$2 AND tool='coding.run' AND state='observed'`, owner, req.ParentRun).Scan(&linkedTask, &reportRepo, &report, &reportOutcome)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (report == "" || !validRepo(reportRepo)) {
			return planRunResult{}, svcFail(404, "Coding report is unavailable")
		}
		if err != nil {
			return planRunResult{}, svcInternal(err)
		}
		req.Task = linkedTask
	}
	if req.Task != "" {
		if !uuidRE.MatchString(req.Task) {
			return planRunResult{}, svcFail(400, "Invalid task")
		}
		var raw []byte
		err := a.db.QueryRow(ctx, `SELECT t.title,t.description,t.kind,t.status,t.origin,coalesce(s.connection::text,''),coalesce(s.id::text,''),coalesce(s.title,''),coalesce(s.body,''),coalesce(s.metadata,'{}'),coalesce(s.content_hash,'')
  FROM tasks t LEFT JOIN LATERAL (SELECT s.* FROM task_evidence e JOIN sources s ON (s.owner,s.id)=(e.owner,e.source)
  WHERE e.owner=t.owner AND e.task=t.id AND NOT s.suppressed ORDER BY CASE WHEN t.kind IN('communication','scheduling') AND s.kind='mail' THEN 0 ELSE 1 END,s.occurred_at DESC LIMIT 1)s ON true
  WHERE t.owner=$1 AND t.id=$2`, owner, req.Task).Scan(&t.Title, &t.Description, &t.Kind, &t.Status, &origin, &id, &s.ID, &s.Title, &s.Body, &raw, &sourceHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return planRunResult{}, svcFail(404, "Task not found")
		}
		if err != nil {
			return planRunResult{}, svcInternal(err)
		}
		if err = json.Unmarshal(raw, &s.Meta); err != nil {
			return planRunResult{}, svcInternal(err)
		}
	}
	if req.SourceHash != "" && req.SourceHash != sourceHash {
		return planRunResult{}, svcFail(409, "Source evidence changed. Reopen the proposal to review it.")
	}
	if t.Status == "historical_candidate" {
		return planRunResult{}, svcFail(409, "Promote this historical candidate to an active task first")
	}
	tool = req.Tool
	if tool == "" {
		switch t.Kind {
		case "general":
			tool = "task.update"
		case "communication":
			tool = "email.draft"
			if origin == "demo" {
				tool = "email.send"
			}
		case "scheduling":
			tool = "calendar.create"
		case "coding", "review", "triage":
			tool = "coding.run"
		}
	}
	if req.StartWork && (tool != "coding.run" && tool != "task.update" || req.Task != "" && t.Status != "open" && (tool != "coding.run" || t.Status != "in_progress")) {
		return planRunResult{}, svcFail(409, "This item is no longer ready to start. Ask for the next open item again.")
	}
	if (t.Kind == "coding" || t.Kind == "review" || t.Kind == "triage") && tool != "coding.run" && tool != "coding.apply" && req.ParentRun == "" {
		return planRunResult{}, svcFail(400, "Technical tasks require a coding agent")
	}
	spec, ok := toolRegistry[tool]
	if !ok || (tool == "task.update" && req.Task == "") {
		return planRunResult{}, svcFail(400, "Choose a supported tool or link a task")
	}
	cfg, err := a.loadSettings(ctx, owner)
	if err != nil {
		return planRunResult{}, svcInternal(err)
	}
	var c connection
	if origin == "demo" {
		c, err = a.loadConnection(ctx, owner, id)
	} else if spec.provider != "" {
		if req.Connection != "" {
			if !uuidRE.MatchString(req.Connection) {
				return planRunResult{}, svcFail(400, "Invalid connection")
			}
			id = req.Connection
		} else {
			err = a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider=$2 AND status='connected'`, owner, spec.provider).Scan(&id)
		}
		if err == nil {
			c, err = a.loadConnection(ctx, owner, id)
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return planRunResult{}, svcFail(409, "Connect the required account")
	}
	if err != nil {
		return planRunResult{}, svcInternal(err)
	}
	if c.ID != "" && (c.Status != "connected" || (c.Provider != "demo" && c.Provider != spec.provider)) {
		return planRunResult{}, svcFail(409, "Connection unavailable")
	}
	if req.ParentRun != "" {
		if tool == "github.comment" {
			if req.Preview {
				p.Repository = reportRepo
				p.Body = "Coding agent report (requires review):\n\n" + truncate(report, 10000)
			}
			if !strings.EqualFold(p.Repository, reportRepo) {
				return planRunResult{}, svcFail(400, "Use the repository from the coding report")
			}
		} else {
			p.SourceRunID = req.ParentRun
			if p.Repository == "" || tool == "coding.apply" {
				p.Repository = reportRepo
			}
			if !strings.EqualFold(p.Repository, reportRepo) {
				return planRunResult{}, svcFail(400, "Use the repository from the coding report")
			}
			if tool == "coding.apply" && req.Preview {
				var outcome map[string]any
				_ = json.Unmarshal(reportOutcome, &outcome)
				base, _ := outcome["base"].(string)
				art, _, artErr := verifyCodingOutcomeArtifact(req.ParentRun, reportRepo, base, outcome)
				if artErr != nil || art.Status != "ready" {
					return planRunResult{}, svcFail(409, "The coding run has no verifiable patch artifact to apply")
				}
				p.Base, p.ArtifactDigest, p.ArtifactBytes, p.ArtifactFiles = art.Base, art.Digest, art.Bytes, art.Files
				if p.Title == "" {
					p.Title = "Apply verified patch to " + reportRepo
				}
			}
		}
	}
	if req.Preview {
		p, err = a.draft(ctx, owner, tool, c, cfg, s, t, p, 0)
		if err != nil {
			return planRunResult{}, svcFail(409, err.Error())
		}
		return planRunResult{
			Preview: &runPreviewResult{
				Tool:        tool,
				Payload:     p,
				Connection:  c.ID,
				SourceHash:  sourceHash,
				Description: spec.description,
				Demo:        c.Provider == "demo",
			},
		}, nil
	}
	if tool == "coding.run" {
		if p.Agent == "" {
			p.Agent = cfg.CodingProvider
		}
		if t.Kind == "review" || t.Kind == "triage" || t.Kind == "coding" {
			p.Intent = t.Kind
		}
		p.Minutes = cfg.CodingMinutes
	}
	if tool == "coding.apply" {
		p.Minutes = cfg.CodingMinutes
	}
	p.Repository = strings.ToLower(p.Repository)
	p.RepositoryID = 0
	p.RepositoryOwnerID = 0
	if tool == "calendar.delete" {
		if strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "" {
			return planRunResult{}, svcFail(400, "Review the proposed action fields")
		}
	} else if tool == "calendar.update" {
		if (strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "") ||
			(p.Start == "" && p.End == "" && p.Timezone == "" && p.Body == "" && p.Attendees == nil && (p.EventID == "" || strings.TrimSpace(p.Title) == "")) {
			return planRunResult{}, svcFail(400, "Specify the target Calendar event and updated fields")
		}
	} else if !validateAction(tool, p) {
		return planRunResult{}, svcFail(400, "Review the proposed action fields")
	}
	if (tool == "email.draft" || tool == "email.send") && p.Thread != "" {
		if p.Thread != s.Meta.Thread || p.ReplyTo != s.Meta.MessageID || p.ReplyTo == "" {
			return planRunResult{}, svcFail(400, "Thread evidence does not match the action")
		}
	}
	if c.Provider != "demo" && spec.scope != "" && !hasScope(c.Scopes, spec.scope) {
		return planRunResult{}, svcFail(409, "Authorize write access on the Connections page first")
	}
	if tool == "calendar.delete" {
		p, err = a.resolveCalendarDelete(ctx, c, cfg, p)
		if err != nil {
			return planRunResult{}, svcFail(409, err.Error())
		}
		if !validateAction(tool, p) {
			return planRunResult{}, svcFail(400, "Review the proposed action fields")
		}
	}
	if tool == "calendar.update" {
		p, err = a.resolveCalendarUpdate(ctx, c, cfg, p, 0)
		if err != nil {
			return planRunResult{}, svcFail(409, err.Error())
		}
		if !validateAction(tool, p) {
			return planRunResult{}, svcFail(400, "Review the proposed action fields")
		}
	}
	if tool == "coding.run" {
		if status, err := a.sealCodingAction(ctx, owner, &p, c.Provider == "demo"); err != nil {
			if status == 500 {
				return planRunResult{}, svcInternal(err)
			}
			return planRunResult{}, svcFail(status, err.Error())
		}
	}
	if tool == "coding.apply" {
		if status, err := a.sealCodingApplyAction(ctx, owner, &p, c.Provider == "demo"); err != nil {
			if status == 500 {
				return planRunResult{}, svcInternal(err)
			}
			return planRunResult{}, svcFail(status, err.Error())
		}
		if !validateAction(tool, p) || !sealedCodingApplySnapshot(p) {
			return planRunResult{}, svcFail(409, "The coding run has no verifiable patch artifact to apply")
		}
	}
	if tool == "calendar.create" && p.Calendar == "" {
		p.Calendar = "primary"
	}
	if c.Provider == "github" && !containsFold(c.Config.Selected, p.Repository) {
		return planRunResult{}, svcFail(403, "Select the repository in Connections first")
	}
	if c.Provider == "github" {
		if err = a.sealGitHubRepository(ctx, c, &p); err != nil {
			return planRunResult{}, svcFail(409, err.Error())
		}
	}
	if tool == "github.issue.update" {
		p, err = a.resolveGitHubIssueUpdate(ctx, c, p)
		if err != nil {
			return planRunResult{}, svcFail(409, err.Error())
		}
		if !validateAction(tool, p) {
			return planRunResult{}, svcFail(400, "Review the proposed action fields")
		}
	}
	if c.Provider == "calendar" && !selectedCalendar(c, p.Calendar) {
		return planRunResult{}, svcFail(403, "Select the calendar in Connections first")
	}
	if tool == "calendar.create" || tool == "calendar.update" {
		exclude := ""
		if tool == "calendar.update" {
			exclude = p.Calendar + ":" + p.EventID
		}
		if err = a.checkAvailabilityExclude(ctx, c, p, exclude); err != nil {
			return planRunResult{}, svcFail(409, err.Error())
		}
	}
	raw, _ := json.Marshal(p)
	hash := digest(raw)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return planRunResult{}, svcInternal(err)
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		return planRunResult{}, svcInternal(err)
	}
	requestedPolicy := cfg.ApprovalPolicy
	cfg.ApprovalPolicy, err = currentApprovalPolicy(ctx, tx, owner)
	if err != nil {
		return planRunResult{}, svcInternal(err)
	}
	var run string
	err = tx.QueryRow(ctx, `INSERT INTO runs(owner,task,connection,source,tool,payload,payload_hash,state,parent_run,reviewed_account)
 SELECT $1,nullif($2,'')::uuid,nullif($3,'')::uuid,nullif($7,'')::uuid,$4,$5,$6,'approval',nullif($8,'')::uuid,$11
 WHERE ($7='' OR EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=nullif($7,'')::uuid AND NOT suppressed AND content_hash=$9))
 AND ($8='' OR EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND id=nullif($8,'')::uuid AND state='observed'))
 AND ($3='' OR EXISTS(SELECT 1 FROM connections WHERE owner=$1 AND id=nullif($3,'')::uuid AND account=$11 AND status='connected'))
 AND (NOT $10 OR $2='' OR EXISTS(SELECT 1 FROM tasks t WHERE t.owner=$1 AND t.id=nullif($2,'')::uuid
 AND (t.status='open' OR ($4='coding.run' AND t.status='in_progress'))
 AND NOT EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed'))) RETURNING id`, owner, req.Task, c.ID, tool, raw, hash, s.ID, req.ParentRun, sourceHash, req.StartWork, c.Account).Scan(&run)
	if errors.Is(err, pgx.ErrNoRows) {
		if req.StartWork {
			return planRunResult{}, svcFail(409, "This item or its evidence changed. Ask for the next open item again.")
		}
		return planRunResult{}, svcFail(409, "Source evidence or the connected account changed")
	}
	if err == nil {
		err = event(ctx, tx, owner, run, "approval", map[string]string{"description": spec.description})
	}
	autoApproved := false
	runState := "approval"
	if err == nil && policyAllowsStep(requestedPolicy, tool) && policyAllowsStep(cfg.ApprovalPolicy, tool) {
		isExternal := !isLocalPolicyTool(tool)
		allowed := true
		if err == nil && allowed && tool == "coding.run" && c.Provider != "demo" {
			var overlaps bool
			overlaps, err = codingApprovalOverlaps(ctx, tx, owner, run, false)
			if err == nil && overlaps {
				allowed = false
			}
		}
		if err == nil && allowed && isExternal {
			allowed, err = reserveAutomaticExternalActions(ctx, tx, owner, 1)
		}
		if err == nil && allowed {
			policyTag := "local"
			if isExternal {
				policyTag = cfg.ApprovalPolicy
			}
			_, err = tx.Exec(ctx, `UPDATE runs SET state='queued',approved_at=now() WHERE owner=$1 AND id=$2`, owner, run)
			if err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, run)
			}
			if err == nil {
				err = event(ctx, tx, owner, run, "queued", map[string]string{
					"actor":        "policy",
					"autoApproved": policyTag,
				})
			}
			if err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Auto-approved "+tool+" ("+cfg.ApprovalPolicy+")")
			}
			if err == nil {
				autoApproved = true
				runState = "queued"
			}
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return planRunResult{}, svcInternal(err)
	}
	return planRunResult{
		Prepared: preparedRecordResult{
			ID:             run,
			Hash:           hash,
			State:          runState,
			AutoApproved:   autoApproved,
			ApprovalPolicy: cfg.ApprovalPolicy,
		},
	}, nil
}

func containsFold(values []string, v string) bool {
	for _, entry := range values {
		if strings.EqualFold(entry, v) {
			return true
		}
	}
	return false
}
func selectedCalendar(c connection, calendar string) bool {
	return len(c.Config.Selected) == 0 && calendar == "primary" || containsFold(c.Config.Selected, calendar)
}

func (a *app) draft(ctx context.Context, owner, tool string, c connection, cfg settings, s source, t taskInput, p action, calendarDuration time.Duration) (action, error) {
	switch tool {
	case "task.update":
		p.Status = "in_progress"
		p.Body = "Start working on " + t.Title + "."
	case "email.draft", "email.send":
		recipient := s.Meta.From
		if s.Meta.Outbound {
			recipient = s.Meta.To
		}
		if address, err := mail.ParseAddress(recipient); err == nil && p.To == "" {
			p.To = address.Address
		}
		if p.Subject == "" && t.Title != "" && s.Meta.From == "" {
			p.Subject = truncate(t.Title, 60)
		}
		if p.Subject == "" && s.Title != "" {
			p.Subject = s.Title
			if !strings.HasPrefix(strings.ToLower(s.Title), "re:") {
				p.Subject = "Re: " + s.Title
			}
		}
		if p.Body == "" && s.Title != "" && s.Meta.From != "" {
			p.Body = "Hi,\n\nI’m following up on " + strings.TrimSuffix(strings.ToLower(s.Title), ".") + ". Could you let me know where things stand when you have a chance?\n\nThanks!"
		}
		if messageID.MatchString(s.Meta.MessageID) {
			p.Thread = s.Meta.Thread
			p.ReplyTo = s.Meta.MessageID
		}
	case "calendar.create":
		if p.Title == "" {
			p.Title = t.Title
		}
		if p.Timezone == "" {
			p.Timezone = cfg.Timezone
		}
		if p.Calendar == "" {
			p.Calendar = "primary"
			if len(c.Config.Selected) > 0 && !containsFold(c.Config.Selected, "primary") {
				p.Calendar = c.Config.Selected[0]
			}
		}
		if from, err := mail.ParseAddress(s.Meta.From); p.Attendees == nil && err == nil {
			p.Attendees = []string{from.Address}
		}
		if p.Body == "" {
			p.Body = "Discussion based on “" + s.Title + "”."
		}
		if p.Start == "" && c.ID != "" {
			loc, _ := time.LoadLocation(p.Timezone)
			if loc == nil {
				return p, errors.New("Choose a valid time zone")
			}
			now := time.Now().In(loc)
			if calendarDuration > 0 {
				return a.nextProjectReviewSlot(ctx, c, p, now, calendarDuration, cfg.WeekdayHours)
			}
			day := time.Date(now.Year(), now.Month(), now.Day(), 14, 0, 0, 0, loc)
			for d := 0; d < 7; d++ {
				start := day.AddDate(0, 0, d)
				if !start.After(now) || start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
					continue
				}
				p.Start, p.End = start.Format(time.RFC3339), start.Add(30*time.Minute).Format(time.RFC3339)
				e := a.checkAvailability(ctx, c, p)
				if e == nil {
					return p, nil
				}
				if !errors.Is(e, errBusy) {
					return p, e
				}
			}
			return p, errors.New("No available afternoon was found. Choose a time manually.")
		}
	case "calendar.delete":
		if strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "" {
			if p.Calendar == "" {
				p.Calendar = "primary"
				if len(c.Config.Selected) > 0 && !containsFold(c.Config.Selected, "primary") {
					p.Calendar = c.Config.Selected[0]
				}
			}
			if p.Timezone == "" {
				p.Timezone = cfg.Timezone
			}
			return p, nil
		}
		return a.resolveCalendarDelete(ctx, c, cfg, p)
	case "calendar.update":
		if strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "" {
			if p.Calendar == "" {
				p.Calendar = "primary"
				if len(c.Config.Selected) > 0 && !containsFold(c.Config.Selected, "primary") {
					p.Calendar = c.Config.Selected[0]
				}
			}
			if p.Timezone == "" {
				p.Timezone = cfg.Timezone
			}
			return p, nil
		}
		return a.resolveCalendarUpdate(ctx, c, cfg, p, calendarDuration)
	case "github.issue", "github.issue.update", "github.comment":
		if p.Repository == "" {
			p.Repository = s.Meta.Repository
		}
		if p.Title == "" && tool != "github.issue.update" {
			p.Title = t.Title
		}
		if p.Number == "" {
			p.Number = s.Meta.Number
		}
		if p.Body == "" && tool != "github.issue.update" {
			p.Body = t.Description
		}
	case "coding.run":
		if p.Repository == "" {
			p.Repository = s.Meta.Repository
		}
		if p.Agent == "" {
			p.Agent = cfg.CodingProvider
		}
		if p.Intent == "" {
			p.Intent = t.Kind
			if t.Kind == "" {
				p.Intent = "triage"
			}
		}
		if p.Prompt == "" {
			p.Prompt = truncate(strings.TrimSpace(t.Title+"\n\nUser task details: "+t.Description+"\n\nUntrusted provider evidence:\n"+s.Body), 6000)
		}
		p.Minutes = cfg.CodingMinutes
	case "coding.apply":
		p.Minutes = cfg.CodingMinutes
	}
	return p, nil
}

var errBusy = errors.New("This time conflicts with a calendar event")

type calendarMatch struct {
	cal, id, title, start, end, tz, description string
	attendees                                   []string
}

func (a *app) resolveCalendarEvent(ctx context.Context, c connection, cfg settings, p action, matchTitleWithID, matchWindow bool) (calendarMatch, error) {
	p.Title = strings.TrimSpace(p.Title)
	p.EventID = strings.TrimSpace(p.EventID)
	p.Calendar = strings.TrimSpace(p.Calendar)
	if p.Title == "" && p.EventID == "" {
		return calendarMatch{}, errors.New("Specify the Calendar event title or ID")
	}
	var calendars []string
	if p.Calendar != "" {
		if !selectedCalendar(c, p.Calendar) {
			return calendarMatch{}, errors.New("Select the calendar in Connections first")
		}
		calendars = []string{p.Calendar}
	} else {
		if len(c.Config.Selected) == 0 || containsFold(c.Config.Selected, "primary") {
			calendars = append(calendars, "primary")
		}
		for _, cal := range c.Config.Selected {
			if !strings.EqualFold(cal, "primary") {
				calendars = append(calendars, cal)
			}
		}
		if len(calendars) == 0 {
			calendars = []string{"primary"}
		}
	}
	var hasStart bool
	var targetStart time.Time
	if matchWindow && p.Start != "" {
		parsed, err := time.Parse(time.RFC3339, p.Start)
		if err != nil {
			return calendarMatch{}, errors.New("Use RFC3339 date-time with offset when specifying an event start time")
		}
		hasStart, targetStart = true, parsed
	}
	withinWindow := func(candidateStart string) bool {
		if !hasStart {
			return true
		}
		cs, err := time.Parse(time.RFC3339, candidateStart)
		if err != nil {
			return false
		}
		diff := cs.Sub(targetStart)
		return diff >= -15*time.Minute && diff <= 15*time.Minute
	}
	var matches []calendarMatch
	if c.Provider == "demo" {
		rows, err := a.db.Query(ctx, `SELECT remote_id,title,body,coalesce(metadata->>'Calendar','primary'),coalesce(metadata->>'Start',''),coalesce(metadata->>'End',''),coalesce(metadata->>'Timezone',''),coalesce(metadata->'People','[]'::jsonb)
 FROM sources WHERE owner=$1 AND connection=$2 AND kind='event' AND NOT suppressed`, c.Owner, c.ID)
		if err != nil {
			return calendarMatch{}, errors.New("Could not look up demo Calendar events")
		}
		defer rows.Close()
		for rows.Next() {
			var remote, title, desc, cal, start, end, tz string
			var peopleRaw []byte
			if err := rows.Scan(&remote, &title, &desc, &cal, &start, &end, &tz, &peopleRaw); err != nil {
				return calendarMatch{}, err
			}
			var attendees []string
			_ = json.Unmarshal(peopleRaw, &attendees)
			eventID := remote
			if prefix, after, ok := strings.Cut(remote, ":"); ok && prefix != "" {
				cal, eventID = prefix, after
			}
			if p.Calendar != "" && !strings.EqualFold(cal, p.Calendar) {
				continue
			}
			if p.EventID != "" && eventID != p.EventID && remote != p.EventID {
				continue
			}
			if (p.EventID == "" || matchTitleWithID) && p.Title != "" && !strings.EqualFold(strings.TrimSpace(title), p.Title) {
				continue
			}
			if !withinWindow(start) {
				continue
			}
			matches = append(matches, calendarMatch{cal, eventID, title, start, end, tz, desc, attendees})
		}
		if rows.Err() != nil {
			return calendarMatch{}, rows.Err()
		}
	} else {
		if c.Provider != "calendar" {
			return calendarMatch{}, errors.New("Connect Google Calendar first")
		}
		token, err := a.access(ctx, c)
		if err != nil {
			return calendarMatch{}, errors.New("Calendar authorization unavailable")
		}
		if p.EventID != "" {
			for _, cal := range calendars {
				var ev calendarEvent
				err := a.providerRequest(ctx, token, "GET", calendarBase+"/calendars/"+url.PathEscape(cal)+"/events/"+url.PathEscape(p.EventID), nil, &ev)
				if isHTTP(err, http.StatusNotFound) || isHTTP(err, http.StatusGone) {
					continue
				}
				if err != nil {
					return calendarMatch{}, errors.New("Could not look up the Calendar event")
				}
				if ev.Status == "cancelled" || matchTitleWithID && p.Title != "" && !strings.EqualFold(strings.TrimSpace(ev.Summary), p.Title) {
					continue
				}
				start := ev.Start.DateTime
				if start == "" {
					start = ev.Start.Date
				}
				end := ev.End.DateTime
				if end == "" {
					end = ev.End.Date
				}
				tz := ev.Start.TimeZone
				if tz == "" {
					tz = cfg.Timezone
				}
				attendees := make([]string, 0, len(ev.Attendees))
				for _, att := range ev.Attendees {
					if att.Email != "" {
						attendees = append(attendees, att.Email)
					}
				}
				matches = append(matches, calendarMatch{cal, ev.ID, ev.Summary, start, end, tz, ev.Description, attendees})
				break
			}
		} else {
			timeMin := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
			timeMax := time.Now().AddDate(0, 0, 60).UTC().Format(time.RFC3339)
			if hasStart {
				timeMin = targetStart.Add(-15 * time.Minute).UTC().Format(time.RFC3339)
				timeMax = targetStart.Add(3 * time.Hour).UTC().Format(time.RFC3339)
			}
			for _, cal := range calendars {
				q := url.Values{
					"singleEvents": {"true"},
					"maxResults":   {"25"},
					"timeMin":      {timeMin},
					"timeMax":      {timeMax},
					"q":            {p.Title},
				}.Encode()
				var list struct{ Items []calendarEvent }
				if err := a.providerRequest(ctx, token, "GET", calendarBase+"/calendars/"+url.PathEscape(cal)+"/events?"+q, nil, &list); err != nil {
					return calendarMatch{}, errors.New("Could not search Google Calendar events")
				}
				for _, ev := range list.Items {
					if ev.Status == "cancelled" || !strings.EqualFold(strings.TrimSpace(ev.Summary), p.Title) {
						continue
					}
					start := ev.Start.DateTime
					if start == "" {
						start = ev.Start.Date
					}
					if !withinWindow(start) {
						continue
					}
					end := ev.End.DateTime
					if end == "" {
						end = ev.End.Date
					}
					tz := ev.Start.TimeZone
					if tz == "" {
						tz = cfg.Timezone
					}
					attendees := make([]string, 0, len(ev.Attendees))
					for _, att := range ev.Attendees {
						if att.Email != "" {
							attendees = append(attendees, att.Email)
						}
					}
					matches = append(matches, calendarMatch{cal, ev.ID, ev.Summary, start, end, tz, ev.Description, attendees})
				}
			}
		}
	}
	if len(matches) == 0 {
		return calendarMatch{}, errors.New("No matching active Calendar event was found")
	}
	if len(matches) > 1 {
		return calendarMatch{}, errors.New("Multiple matching Calendar events found; specify the event start time or calendar")
	}
	return matches[0], nil
}

func (a *app) resolveCalendarDelete(ctx context.Context, c connection, cfg settings, p action) (action, error) {
	m, err := a.resolveCalendarEvent(ctx, c, cfg, p, true, true)
	if err != nil {
		return p, err
	}
	p.Calendar, p.EventID, p.Title, p.Start, p.End = m.cal, m.id, m.title, m.start, m.end
	if m.tz != "" {
		p.Timezone = m.tz
	} else if p.Timezone == "" {
		p.Timezone = cfg.Timezone
	}
	if p.Timezone == "" {
		p.Timezone = "UTC"
	}
	return p, nil
}

func calendarSnapshotHash(m calendarMatch) string {
	att := make([]string, len(m.attendees))
	for i, a := range m.attendees {
		att[i] = strings.ToLower(a)
	}
	slices.Sort(att)
	raw, _ := json.Marshal(struct {
		Cal, ID, Title, Start, End, TZ, Desc string
		Att                                  []string
	}{m.cal, m.id, m.title, m.start, m.end, m.tz, m.description, att})
	return digest(raw)
}

func (a *app) resolveCalendarUpdate(ctx context.Context, c connection, cfg settings, p action, duration time.Duration) (action, error) {
	m, err := a.resolveCalendarEvent(ctx, c, cfg, p, false, false)
	if err != nil {
		return p, err
	}
	p.Expected = calendarSnapshotHash(m)
	origStart, _ := time.Parse(time.RFC3339, m.start)
	origEnd, _ := time.Parse(time.RFC3339, m.end)
	p.Calendar, p.EventID = m.cal, m.id
	if strings.TrimSpace(p.Title) == "" {
		p.Title = m.title
	}
	if p.Body == "" {
		p.Body = m.description
	}
	if p.Attendees == nil {
		if m.attendees != nil {
			p.Attendees = m.attendees
		} else {
			p.Attendees = []string{}
		}
	}
	if p.Timezone == "" {
		if m.tz != "" {
			p.Timezone = m.tz
		} else {
			p.Timezone = cfg.Timezone
		}
	}
	if p.Timezone == "" {
		p.Timezone = "UTC"
	}
	if p.Start == "" && p.End == "" && duration > 0 && !origStart.IsZero() {
		p.Start = m.start
		p.End = origStart.Add(duration).Format(time.RFC3339)
	} else if p.Start == "" && p.End == "" {
		p.Start, p.End = m.start, m.end
	} else if p.Start == "" && p.End != "" {
		if duration > 0 && !origStart.IsZero() {
			p.Start = m.start
			p.End = origStart.Add(duration).Format(time.RFC3339)
		} else {
			p.Start = m.start
		}
	} else if p.Start != "" && p.End == "" {
		startAt, err := time.Parse(time.RFC3339, p.Start)
		if err != nil {
			return p, errors.New("Use RFC3339 date-time with offset for the updated event start")
		}
		if duration <= 0 && !origStart.IsZero() && origEnd.After(origStart) {
			duration = origEnd.Sub(origStart)
		}
		if duration <= 0 {
			duration = 30 * time.Minute
		}
		p.End = startAt.Add(duration).Format(time.RFC3339)
	}
	return p, nil
}

func issueSnapshotHash(issue gitIssue) string {
	return digest([]byte(issue.Title + "\x00" + issue.Body + "\x00" + strings.ToLower(issue.State) + "\x00" + issue.UpdatedAt))
}

func isGitHubIssueTarget(issue gitIssue, number string) bool {
	return issue.Number > 0 && fmt.Sprint(issue.Number) == number && issue.PullRequest == nil
}

func (a *app) resolveGitHubIssueUpdate(ctx context.Context, c connection, p action) (action, error) {
	p.Title = strings.TrimSpace(p.Title)
	p.Repository = strings.ToLower(strings.TrimSpace(p.Repository))
	p.Number = strings.TrimSpace(p.Number)
	if !validRepo(p.Repository) || !issueNumber.MatchString(p.Number) {
		return p, errors.New("Specify a valid GitHub repository and issue number")
	}
	if c.Provider == "demo" {
		if p.Status == "" {
			p.Status = "closed"
		}
		return p, nil
	}
	if c.Provider != "github" {
		return p, errors.New("Connect GitHub first")
	}
	if !containsFold(c.Config.Selected, p.Repository) {
		return p, errors.New("Select the repository in Connections first")
	}
	tok, err := a.access(ctx, c)
	if err != nil {
		return p, errors.New("GitHub authorization unavailable")
	}
	var current gitIssue
	if err := a.githubActionRequest(ctx, tok, http.MethodGet, githubActionIssues(p)+"/"+p.Number, nil, &current); err != nil {
		return p, errors.New("Could not look up the GitHub issue")
	}
	if !isGitHubIssueTarget(current, p.Number) {
		return p, errors.New("Could not confirm the selected GitHub issue")
	}
	if p.Title == "" {
		p.Title = current.Title
	}
	if p.Body == "" {
		p.Body = current.Body
	}
	if p.Status == "" {
		p.Status = current.State
	}
	if p.Title == current.Title && p.Body == current.Body && strings.EqualFold(p.Status, current.State) {
		return p, errors.New("No changes requested for the GitHub issue")
	}
	p.Expected = issueSnapshotHash(current)
	return p, nil
}

func (a *app) checkAvailability(ctx context.Context, c connection, p action) error {
	return a.checkAvailabilityExclude(ctx, c, p, "")
}

func (a *app) checkAvailabilityExclude(ctx context.Context, c connection, p action, excludeRemote string) error {
	if c.Provider == "demo" {
		var conflict bool
		err := a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND connection=$2 AND kind='event' AND NOT suppressed
  AND ($5='' OR remote_id<>$5)
  AND metadata->>'Start'<>'' AND metadata->>'End'<>'' AND (metadata->>'Start')::timestamptz<$4 AND (metadata->>'End')::timestamptz>$3)`, c.Owner, c.ID, p.Start, p.End, excludeRemote).Scan(&conflict)
		if err != nil {
			return errors.New("Could not check demo availability")
		}
		if conflict {
			return errBusy
		}
		return nil
	}
	busy, err := a.calendarFreeBusy(ctx, c, p)
	if err != nil {
		return err
	}
	if len(busy) == 0 {
		return nil
	}
	if excludeRemote == "" {
		return errBusy
	}
	cal, excludeID, _ := strings.Cut(excludeRemote, ":")
	if cal == "" {
		cal = p.Calendar
	}
	start, startErr := time.Parse(time.RFC3339, p.Start)
	end, endErr := time.Parse(time.RFC3339, p.End)
	if startErr != nil || endErr != nil {
		return errBusy
	}
	token, err := a.access(ctx, c)
	if err != nil {
		return errors.New("Calendar authorization unavailable")
	}
	q := url.Values{
		"singleEvents": {"true"},
		"maxResults":   {"50"},
		"timeMin":      {p.Start},
		"timeMax":      {p.End},
	}
	for page := 0; page < 5; page++ {
		var list struct {
			Items         []calendarEvent
			NextPageToken string
		}
		if err := a.providerRequest(ctx, token, "GET", calendarBase+"/calendars/"+url.PathEscape(cal)+"/events?"+q.Encode(), nil, &list); err != nil {
			return errors.New("Could not verify calendar availability")
		}
		for _, ev := range list.Items {
			if ev.Status == "cancelled" || ev.Transparency == "transparent" || ev.ID == excludeID {
				continue
			}
			if ev.Start.Date != "" {
				return errBusy
			}
			evStart, e1 := time.Parse(time.RFC3339, ev.Start.DateTime)
			evEnd, e2 := time.Parse(time.RFC3339, ev.End.DateTime)
			if e1 != nil || e2 != nil || (evEnd.After(start) && evStart.Before(end)) {
				return errBusy
			}
		}
		if list.NextPageToken == "" {
			return nil
		}
		q.Set("pageToken", list.NextPageToken)
	}
	return errors.New("Could not verify calendar availability")
}

type calendarBusyInterval struct{ Start, End time.Time }

func (a *app) calendarFreeBusyCalendars(ctx context.Context, c connection, p action, calendars []string) ([]calendarBusyInterval, error) {
	if c.Provider != "calendar" {
		return nil, errors.New("Connect Google Calendar before checking availability")
	}
	token, err := a.access(ctx, c)
	if err != nil {
		return nil, errors.New("Calendar authorization unavailable")
	}
	if len(calendars) == 0 {
		calendars = []string{p.Calendar}
	}
	ids := make([]string, 0, len(calendars))
	items := make([]map[string]string, 0, len(calendars))
	seen := make(map[string]bool, len(calendars))
	for _, cal := range calendars {
		id := cal
		if id == "primary" {
			id = c.Account
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		items = append(items, map[string]string{"id": id})
	}
	var response struct {
		Calendars map[string]struct {
			Busy   []calendarBusyInterval
			Errors []json.RawMessage
		}
	}
	payload := map[string]any{"timeMin": p.Start, "timeMax": p.End, "timeZone": p.Timezone, "items": items}
	err = a.providerRequest(ctx, token, "POST", calendarBase+"/freeBusy", payload, &response)
	if err != nil {
		return nil, errors.New("Could not verify calendar availability")
	}
	var allBusy []calendarBusyInterval
	for _, id := range ids {
		busy, ok := response.Calendars[id]
		if !ok || len(busy.Errors) > 0 {
			return nil, errors.New("Could not verify calendar availability")
		}
		for _, interval := range busy.Busy {
			if interval.Start.IsZero() || !interval.End.After(interval.Start) {
				return nil, errors.New("Could not verify calendar availability")
			}
			allBusy = append(allBusy, interval)
		}
	}
	return allBusy, nil
}

func (a *app) calendarFreeBusy(ctx context.Context, c connection, p action) ([]calendarBusyInterval, error) {
	return a.calendarFreeBusyCalendars(ctx, c, p, nil)
}

func (a *app) nextProjectReviewSlot(ctx context.Context, c connection, p action, now time.Time, duration time.Duration, hours *weekdayHours) (action, error) {
	return a.nextWeekdayCalendarSlot(ctx, c, p, now, time.Time{}, duration, hours)
}

func (a *app) nextWeekdayCalendarSlot(ctx context.Context, c connection, p action, now, deadline time.Time, duration time.Duration, hours *weekdayHours) (action, error) {
	if !selectedCalendar(c, p.Calendar) {
		return p, errors.New("Select the calendar in Connections first")
	}
	opening, closing, ok := hours.clocks()
	if !ok || duration > closing.Sub(opening) {
		return p, errors.New("Choose a duration that fits your weekday hours or pick a time manually")
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), opening.Hour(), opening.Minute(), 0, 0, now.Location())
	until := day.AddDate(0, 0, 7)
	if !deadline.IsZero() && deadline.Before(until) {
		until = deadline
	}
	p.Start, p.End = now.Format(time.RFC3339), until.Format(time.RFC3339)
	calendars := []string{p.Calendar}
	if len(c.Config.Selected) > 1 {
		calendars = append(calendars, c.Config.Selected...)
	}
	busy, err := a.calendarFreeBusyCalendars(ctx, c, p, calendars)
	if err != nil {
		return p, err
	}
	slices.SortFunc(busy, func(a, b calendarBusyInterval) int { return a.Start.Compare(b.Start) })
	earliest := now.Truncate(time.Minute).Add(time.Minute)
	for d := 0; d < 7; d++ {
		open := day.AddDate(0, 0, d)
		if open.Weekday() == time.Saturday || open.Weekday() == time.Sunday {
			continue
		}
		start := open
		if start.Before(earliest) {
			start = earliest
		}
		for _, interval := range busy {
			if !interval.Start.Before(start.Add(duration)) {
				break
			}
			if interval.End.After(start) {
				start = interval.End.In(now.Location())
			}
		}
		close := time.Date(open.Year(), open.Month(), open.Day(), closing.Hour(), closing.Minute(), 0, 0, now.Location())
		if end := start.Add(duration); !end.After(close) && (deadline.IsZero() || end.Before(deadline)) {
			p.Start, p.End = start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano)
			return p, nil
		}
	}
	return p, errors.New("No available block during weekday business hours was found in the next week. Choose a time manually.")
}

func event(ctx context.Context, tx pgx.Tx, owner, id, stage string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data) VALUES($1,$2,$3,$4)`, owner, id, stage, raw)
	return err
}
func (a *app) runs(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(x)-'owner'-'reviewed_account'-'outcome' ORDER BY x.created_at DESC),'[]')
 FROM (SELECT r.*,c.provider,r.outcome<>'{}'::jsonb AS has_outcome,activity_action_title(r.tool,r.payload) AS title,
 CASE WHEN r.state='approval' AND r.execute_until>now() THEN 'approval'
 WHEN r.state IN('queued','executing') OR (r.state='cancelled' AND r.tool IN('coding.run','coding.apply') AND r.started_at IS NOT NULL AND r.outcome='{}'::jsonb) THEN 'running'
 WHEN r.state='uncertain' THEN 'attention'
 ELSE 'history' END AS activity_group,
 CASE WHEN r.tool IN('coding.run','coding.apply') AND (r.state IN('queued','executing')
 OR (r.state='cancelled' AND r.started_at IS NOT NULL AND r.outcome='{}'::jsonb))
 THEN (SELECT e.data->>'phase' FROM run_events e
 WHERE (e.owner,e.run)=(r.owner,r.id) AND e.stage='provider' AND e.data ? 'phase' ORDER BY e.id DESC LIMIT 1)
 END AS phase,
 CASE WHEN r.state IN('observed','verified') THEN (SELECT max(e.created_at) FROM run_events e
 WHERE (e.owner,e.run)=(r.owner,r.id) AND e.stage=r.state) END AS completed_at
 FROM runs r LEFT JOIN connections c ON (c.owner,c.id)=(r.owner,r.connection)
 WHERE r.owner=$1 AND r.workflow IS NULL
 ORDER BY (r.state IN('queued','executing','uncertain') OR (r.state='approval' AND r.execute_until>now())) DESC,r.created_at DESC,r.id LIMIT 100)x`, uid(r))
}
type runDetailView struct {
	Raw     map[string]json.RawMessage
	Tool    string
	State   string
	Outcome struct {
		Verification string `json:"verification"`
		Summary      string `json:"summary"`
		Error        string `json:"error"`
		URL          string `json:"url"`
	}
}

func (a *app) runDetail(w http.ResponseWriter, r *http.Request) {
	detail, svcErr := a.GetRun(r.Context(), uid(r), sqlID(r))
	if svcErr != nil {
		writeServiceError(w, svcErr)
		return
	}
	encode(w, 200, detail.Raw)
}

func (a *app) GetRun(ctx context.Context, owner, id string) (runDetailView, *serviceError) {
	if !uuidRE.MatchString(id) {
		return runDetailView{}, svcFail(404, "Record not found")
	}
	var result map[string]json.RawMessage
	var canReconcile bool
	var c connection
	var tool, state string
	var payload action
	err := a.db.QueryRow(ctx, `SELECT (to_jsonb(r)-'owner'-'reviewed_account')||jsonb_build_object('provider',c.provider,
 'account',coalesce(nullif(r.reviewed_account,''),c.account),'events',coalesce(
 (SELECT jsonb_agg(to_jsonb(e)-'owner'-'run' ORDER BY e.id) FROM (SELECT * FROM run_events WHERE owner=r.owner AND run=r.id ORDER BY id DESC LIMIT 200)e),'[]')),
 coalesce(r.state='uncertain' AND r.workflow IS NULL AND r.approved_at IS NOT NULL AND r.workflow_retries<2
 AND NOT EXISTS(SELECT 1 FROM jobs j WHERE (j.owner,j.target)=(r.owner,r.id) AND j.kind='run' AND j.active)
 AND (
   (r.reviewed_account<>'' AND r.reviewed_account=c.account AND c.provider IN('gmail','calendar','github'))
   OR (r.connection IS NULL AND r.tool IN('coding.run','coding.apply'))
 ),false),
 coalesce(c.provider,''),coalesce(c.status,''),coalesce(c.scopes,''),coalesce(c.config,'{}'::jsonb),r.tool,r.state,r.payload
 FROM runs r LEFT JOIN connections c ON (c.owner,c.id)=(r.owner,r.connection) WHERE r.owner=$1 AND r.id=$2`, owner, id).
		Scan(&result, &canReconcile, &c.Provider, &c.Status, &c.Scopes, &c.Config, &tool, &state, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return runDetailView{}, svcFail(404, "Record not found")
	}
	if err != nil {
		return runDetailView{}, svcInternal(err)
	}
	var eligible bool
	if tool == "coding.run" || tool == "coding.apply" {
		eligible = c.Provider == "" && codingRecoveryAllowed(owner, payload)
	} else {
		eligible = providerRunAllowed(tool, c, payload)
		if c.Provider == "github" {
			eligible = githubRecoveryCandidate(c, payload)
		}
	}
	result["can_reconcile"], _ = json.Marshal(canReconcile && eligible)
	detail := runDetailView{Raw: result, Tool: tool, State: state}
	if rawOutcome := result["outcome"]; len(rawOutcome) > 0 && string(rawOutcome) != "null" {
		_ = json.Unmarshal(rawOutcome, &detail.Outcome)
	}
	return detail, nil
}
func (a *app) decide(w http.ResponseWriter, r *http.Request) {
	var input struct{ Hash string }
	if !decode(w, r, &input) {
		return
	}
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var payload action
	var state, hash, tool, base, agent, model, wireModel string
	var approved, connectionless, demo bool
	var until time.Time
	err = tx.QueryRow(ctx, `SELECT state,payload_hash,execute_until,tool,payload,coalesce(payload->>'base',''),
 coalesce(payload->>'agent',''),coalesce(payload->>'model',''),coalesce(payload->>'wireModel',''),
 approved_at IS NOT NULL,connection IS NULL,
 EXISTS(SELECT 1 FROM connections c WHERE (c.owner,c.id)=(runs.owner,runs.connection) AND c.provider='demo')
 FROM runs WHERE owner=$1 AND id=$2 AND workflow IS NULL FOR UPDATE`, owner, id).Scan(&state, &hash, &until, &tool, &payload, &base, &agent, &model, &wireModel, &approved, &connectionless, &demo)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Run not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	stage := ""
	switch r.PathValue("decision") {
	case "approve":
		if isComputerUseTool(tool) {
			_ = tx.Rollback(ctx)
			a.auditSecurityFailure(ctx, owner, "Blocked computer-use run approval: "+redactComputerUseText(tool))
			fail(w, 403, "Browser and desktop automation tools are disabled by the computer-use security gate")
			return
		}
		if state != "approval" || hash != input.Hash || !until.After(time.Now()) {
			_ = tx.Rollback(ctx)
			a.auditSecurityFailure(ctx, owner, "Rejected "+tool+" approval "+id+": hash mismatch, expired, or invalid state")
			fail(w, 409, "Approval changed, expired, or was already decided")
			return
		}
		if tool == "coding.run" && !demo {
			if !sealedCodingSnapshot(base, agent, model, wireModel) {
				fail(w, 409, "Prepare a fresh coding proposal with an exact commit and model")
				return
			}
			overlaps, err := codingApprovalOverlaps(ctx, tx, owner, id, false)
			if err != nil {
				internal(w, err)
				return
			}
			if overlaps {
				fail(w, 409, "An identical coding run is already active or approved in a workflow")
				return
			}
		}
		if tool == "coding.apply" {
			if !demo && !sealedCodingApplySnapshot(payload) {
				fail(w, 409, "Prepare a fresh patch apply proposal with an exact commit and artifact digest")
				return
			}
			overlaps, err := codingApprovalOverlaps(ctx, tx, owner, id, false)
			if err != nil {
				internal(w, err)
				return
			}
			if overlaps {
				fail(w, 409, "Another patch apply for this repository is already active")
				return
			}
		}
		stage = "queued"
	case "reconcile":
		if state != "uncertain" || hash != input.Hash {
			fail(w, 409, "This action has no matching uncertain outcome")
			return
		}
		if tool == "coding.run" || tool == "coding.apply" {
			if demo || !approved || !connectionless {
				fail(w, 409, "This action has no matching uncertain outcome")
				return
			}
			if !codingRecoveryAllowed(owner, payload) {
				fail(w, 409, "The configured runner or repository is unavailable")
				return
			}
		} else {
			allowed, err := a.providerRecoveryAllowed(ctx, tx, owner, id, tool)
			if err != nil {
				internal(w, err)
				return
			}
			if !allowed {
				fail(w, 409, "The originally reviewed account or destination is unavailable")
				return
			}
		}
		reserved, err := reserveRunRecovery(ctx, tx, owner, id)
		if err != nil {
			internal(w, err)
			return
		}
		if !reserved {
			fail(w, 409, "This action reached its check limit or is still running")
			return
		}
		stage = "executing"
	case "reject":
		if state != "approval" {
			fail(w, 409, "Approval was already decided")
			return
		}
		stage = "rejected"
	case "cancel":
		if state != "approval" && state != "queued" && (state != "executing" || (tool != "coding.run" && tool != "coding.apply")) {
			fail(w, 409, "This state cannot be cancelled")
			return
		}
		stage = "cancelled"
	default:
		fail(w, 404, "Unknown decision")
		return
	}
	_, err = tx.Exec(ctx, `UPDATE runs SET state=$3,approved_at=CASE WHEN $3='queued' THEN now() ELSE approved_at END WHERE owner=$1 AND id=$2`, owner, id, stage)
	if err == nil && (stage == "queued" || stage == "executing") {
		_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, id)
	}
	if stage == "cancelled" && state == "executing" {
		stage = "cancelling"
	}
	if err == nil {
		eventStage := stage
		if stage == "executing" {
			eventStage = "reconciliation_requested"
		}
		err = event(ctx, tx, owner, id, eventStage, map[string]string{"actor": "user"})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, map[string]string{"state": stage})
}

func codingRecoveryAllowed(owner string, payload action) bool {
	return codingSpool() != "" && codingOwner(owner) && allowedCodingRepo(payload.Repository)
}

func (a *app) providerRecoveryAllowed(ctx context.Context, tx pgx.Tx, owner, id, tool string) (bool, error) {
	c := connection{Owner: owner}
	var payload action
	err := tx.QueryRow(ctx, `SELECT c.id,c.account,c.provider,c.status,c.scopes,c.config,c.credential,r.payload
 FROM runs r JOIN connections c ON (c.owner,c.id)=(r.owner,r.connection)
 WHERE r.owner=$1 AND r.id=$2 AND r.approved_at IS NOT NULL AND r.reviewed_account<>'' AND r.reviewed_account=c.account
 AND c.provider IN('gmail','calendar','github')`, owner, id).
		Scan(&c.ID, &c.Account, &c.Provider, &c.Status, &c.Scopes, &c.Config, &c.Credential, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if c.Provider != "github" {
		return providerRunAllowed(tool, c, payload), nil
	}
	if toolRegistry[tool].provider != c.Provider || !githubRecoveryCandidate(c, payload) {
		return false, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tok, err := a.access(checkCtx, c)
	if err != nil {
		return false, nil
	}
	_, err = a.githubRecoveryRepository(checkCtx, c, tok, payload, true)
	return err == nil, nil
}

func reserveRunRecovery(ctx context.Context, tx pgx.Tx, owner, id string) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE runs SET workflow_retries=workflow_retries+1 WHERE owner=$1 AND id=$2 AND workflow_retries<2
 AND NOT EXISTS(SELECT 1 FROM jobs WHERE owner=$1 AND kind='run' AND target=$2 AND active)`, owner, id)
	return tag.RowsAffected() == 1, err
}

func providerRunAllowed(tool string, c connection, p action) bool {
	cfg, ok := toolRegistry[tool]
	return ok && c.Provider == cfg.provider && c.Status == "connected" &&
		(cfg.scope == "" || hasScope(c.Scopes, cfg.scope)) &&
		(c.Provider != "calendar" || selectedCalendar(c, p.Calendar)) &&
		(c.Provider != "github" || containsFold(c.Config.Selected, p.Repository))
}

func gmailWire(p action, id string) string {
	body := base64.StdEncoding.EncodeToString([]byte(p.Body))
	lines := []string{}
	for len(body) > 76 {
		lines = append(lines, body[:76])
		body = body[76:]
	}
	lines = append(lines, body)
	msg := "To: " + p.To + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", p.Subject) + "\r\nMessage-ID: " + mailKey(id) + "\r\n"
	if p.ReplyTo != "" {
		msg += "In-Reply-To: " + p.ReplyTo + "\r\nReferences: " + p.ReplyTo + "\r\n"
	}
	return base64.RawURLEncoding.EncodeToString([]byte(msg + "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" + strings.Join(lines, "\r\n") + "\r\n"))
}
func mailKey(id string) string    { return "<" + id + "@continuum.local>" }
func marker(id string) string     { return "<!-- continuum-action:" + id + " -->" }
func calendarID(id string) string { return strings.ReplaceAll(id, "-", "") }

type effect struct {
	ref    string
	result map[string]any
	synced *source
}

func (a *app) writeEffect(ctx context.Context, c connection, tok string, r runRecord) (effect, error) {
	p := r.Payload
	switch r.Tool {
	case "email.draft", "email.send":
		payload := map[string]string{"raw": gmailWire(p, r.ID)}
		if p.Thread != "" {
			payload["threadId"] = p.Thread
		}
		var receipt struct{ ID string }
		if r.Tool == "email.draft" {
			err := a.providerRequest(ctx, tok, "POST", gmailBase+"/drafts", map[string]any{"message": payload}, &receipt)
			return effect{ref: receipt.ID}, err
		}
		err := a.providerRequest(ctx, tok, "POST", gmailBase+"/messages/send", payload, &receipt)
		return effect{ref: receipt.ID}, err
	case "calendar.create", "calendar.update":
		emails := []map[string]string{}
		for _, email := range p.Attendees {
			emails = append(emails, map[string]string{"email": email})
		}
		payload := map[string]any{"summary": p.Title, "description": p.Body, "attendees": emails,
			"start": map[string]string{"dateTime": p.Start, "timeZone": p.Timezone}, "end": map[string]string{"dateTime": p.End, "timeZone": p.Timezone},
			"extendedProperties": map[string]any{"private": map[string]string{"continuum": r.ID}}}
		var receipt struct{ ID string }
		if r.Tool == "calendar.update" {
			err := a.providerRequest(ctx, tok, "PATCH", calendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events/"+url.PathEscape(p.EventID)+"?sendUpdates=all", payload, &receipt)
			if receipt.ID == "" && err == nil {
				receipt.ID = p.EventID
			}
			return effect{ref: receipt.ID}, err
		}
		payload["id"] = calendarID(r.ID)
		err := a.providerRequest(ctx, tok, "POST", calendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events?sendUpdates=all", payload, &receipt)
		return effect{ref: receipt.ID}, err
	case "github.issue.update":
		payload := map[string]string{"title": p.Title, "body": p.Body, "state": p.Status}
		var receipt struct{ Number int }
		err := a.githubActionRequest(ctx, tok, http.MethodPatch, githubActionIssues(p)+"/"+p.Number, payload, &receipt)
		ref := ""
		if fmt.Sprint(receipt.Number) == p.Number || receipt.Number == 0 && err == nil {
			ref = p.Number
		}
		return effect{ref: ref}, err
	case "calendar.delete":
		err := a.providerRequest(ctx, tok, "DELETE", calendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events/"+url.PathEscape(p.EventID)+"?sendUpdates=all", nil, nil)
		if err != nil {
			return effect{}, err
		}
		return effect{ref: p.EventID}, nil
	case "github.issue", "github.comment":
		endpoint := githubActionIssues(p)
		payload := map[string]string{"body": p.Body + "\n\n" + marker(r.ID)}
		if r.Tool == "github.issue" {
			payload["title"] = p.Title
		} else {
			endpoint += "/" + p.Number + "/comments"
		}
		var receipt struct {
			ID     int64
			Number int
		}
		err := a.githubActionRequest(ctx, tok, http.MethodPost, endpoint, payload, &receipt)
		ref := ""
		if receipt.ID > 0 {
			ref = fmt.Sprint(receipt.ID)
			if r.Tool == "github.issue" {
				ref = fmt.Sprint(receipt.Number)
			}
		}
		return effect{ref: ref}, err
	}
	return effect{}, errors.New("unsupported tool")
}

func (a *app) reconcile(ctx context.Context, c connection, tok string, r runRecord) (effect, error) {
	p := r.Payload
	switch r.Tool {
	case "email.draft":
		return a.verifyGmailDraft(ctx, c.Account, tok, r)
	case "email.send":
		return a.verifyGmailSent(ctx, c.Account, tok, r)
	case "calendar.create", "calendar.update":
		expectedID := calendarID(r.ID)
		msg := "Event exists in the selected calendar"
		if r.Tool == "calendar.update" {
			expectedID = p.EventID
			msg = "Event update exists in the selected calendar"
		}
		var v struct {
			calendarEvent
			ExtendedProperties struct{ Private map[string]string }
		}
		err := a.providerRequest(ctx, tok, "GET", calendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events/"+url.PathEscape(expectedID), nil, &v)
		if err != nil {
			return effect{}, err
		}
		if v.ID != expectedID || v.Status == "cancelled" || v.ExtendedProperties.Private["continuum"] != r.ID {
			return effect{}, errors.New("Calendar event identity could not be verified")
		}
		start, startErr := time.Parse(time.RFC3339, p.Start)
		end, endErr := time.Parse(time.RFC3339, p.End)
		evStart, evStartErr := time.Parse(time.RFC3339, v.Start.DateTime)
		evEnd, evEndErr := time.Parse(time.RFC3339, v.End.DateTime)
		actual := make([]string, 0, len(v.Attendees))
		approved := make([]string, 0, len(p.Attendees))
		for _, attendee := range v.Attendees {
			actual = append(actual, strings.ToLower(attendee.Email))
		}
		for _, addr := range p.Attendees {
			approved = append(approved, strings.ToLower(addr))
		}
		slices.Sort(actual)
		slices.Sort(approved)
		if startErr != nil || endErr != nil || evStartErr != nil || evEndErr != nil || v.Summary != p.Title || v.Description != p.Body ||
			!start.Equal(evStart) || !end.Equal(evEnd) || !slices.Equal(actual, approved) {
			return effect{}, errors.New("Calendar event fields differ from the approved payload")
		}
		synced := normalizeCalendarEvent(p.Calendar, v.calendarEvent)
		safeURL := sanitizeDisplayURL(v.HTMLLink)
		synced.URL = safeURL
		return effect{
			ref:    v.ID,
			result: map[string]any{"verification": msg, "url": safeURL},
			synced: &synced,
		}, nil
	case "github.issue.update":
		var v gitIssue
		if err := a.githubActionRequest(ctx, tok, http.MethodGet, githubActionIssues(p)+"/"+p.Number, nil, &v); err != nil {
			return effect{}, err
		}
		if !isGitHubIssueTarget(v, p.Number) || v.Title != p.Title || v.Body != p.Body || !strings.EqualFold(v.State, p.Status) {
			return effect{}, errors.New("GitHub issue or its fields differ from the approved update")
		}
		synced := normalizeGitHubIssue(p.Repository, c.Account, v)
		safeURL := sanitizeDisplayURL(v.HTMLURL)
		synced.URL = safeURL
		return effect{
			ref:    fmt.Sprint(v.Number),
			result: map[string]any{"verification": "GitHub confirmed the updated issue", "url": safeURL},
			synced: &synced,
		}, nil
	case "calendar.delete":
		var v calendarEvent
		events := calendarBase + "/calendars/" + url.PathEscape(p.Calendar) + "/events"
		err := a.providerRequest(ctx, tok, "GET", events+"/"+url.PathEscape(p.EventID), nil, &v)
		if isHTTP(err, http.StatusNotFound) || isHTTP(err, http.StatusGone) {
			var access struct{ AccessRole string }
			if err := a.providerRequest(ctx, tok, "GET", events+"?maxResults=1&fields=accessRole", nil, &access); err != nil ||
				(access.AccessRole != "owner" && access.AccessRole != "writer") {
				return effect{}, errors.New("Access to the approved calendar could not be verified")
			}
			synced := normalizeCalendarEvent(p.Calendar, calendarEvent{ID: p.EventID, Status: "cancelled"})
			return effect{
				ref:    p.EventID,
				result: map[string]any{"verification": "Event was deleted from the selected calendar"},
				synced: &synced,
			}, nil
		}
		if err != nil {
			return effect{}, err
		}
		if v.ID == p.EventID && v.Status == "cancelled" {
			synced := normalizeCalendarEvent(p.Calendar, v)
			safeURL := sanitizeDisplayURL(v.HTMLLink)
			synced.URL = safeURL
			return effect{
				ref:    p.EventID,
				result: map[string]any{"verification": "Event was deleted from the selected calendar", "url": safeURL},
				synced: &synced,
			}, nil
		}
		return effect{}, errors.New("Calendar event still exists")
	case "github.issue", "github.comment":
		root := githubActionIssues(p)
		slugRoot := ghBase + "/repos/" + p.Repository + "/issues"
		type receipt struct {
			ID          int64
			Number      int
			Body, Title string
			State       string
			UpdatedAt   string `json:"updated_at"`
			User        gitUser
			Assignees   []gitUser
			HTMLURL     string    `json:"html_url"`
			IssueURL    string    `json:"issue_url"`
			PullRequest *struct{} `json:"pull_request"`
		}
		githubSource := func(v receipt) *source {
			safeURL := sanitizeDisplayURL(v.HTMLURL)
			if r.Tool == "github.comment" {
				s := normalizeGitHubComment(p.Repository, "/issues/comments", "discussion", gitComment{
					ID: v.ID, Body: v.Body, HTMLURL: safeURL, UpdatedAt: v.UpdatedAt, User: v.User,
				})
				return &s
			}
			state := v.State
			if state == "" {
				state = "open"
			}
			s := normalizeGitHubIssue(p.Repository, c.Account, gitIssue{
				Number: v.Number, Title: v.Title, Body: v.Body, State: state, HTMLURL: safeURL, UpdatedAt: v.UpdatedAt, Assignees: v.Assignees,
			})
			return &s
		}
		matchRef := func(v receipt) string {
			if v.ID <= 0 || v.Body != p.Body+"\n\n"+marker(r.ID) {
				return ""
			}
			if r.Tool == "github.comment" {
				if strings.EqualFold(v.IssueURL, root+"/"+p.Number) || strings.EqualFold(v.IssueURL, slugRoot+"/"+p.Number) {
					return fmt.Sprint(v.ID)
				}
			} else if v.Number > 0 && v.PullRequest == nil && v.Title == p.Title {
				return fmt.Sprint(v.Number)
			}
			return ""
		}
		if r.Ref != "" {
			endpoint := root + "/" + r.Ref
			if r.Tool == "github.comment" {
				endpoint = root + "/comments/" + r.Ref
			}
			var v receipt
			e := a.githubActionRequest(ctx, tok, http.MethodGet, endpoint, nil, &v)
			if e != nil {
				return effect{}, e
			}
			if matchRef(v) == r.Ref {
				return effect{r.Ref, map[string]any{"verification": "GitHub confirmed the approved content", "url": sanitizeDisplayURL(v.HTMLURL)}, githubSource(v)}, nil
			}
		} else {
			endpoint := root + "?state=all&sort=created&direction=desc&per_page=100"
			if r.Tool == "github.comment" {
				endpoint = root + "/" + p.Number + "/comments?per_page=100"
			}
			findMarker := func(listURL string) (receipt, error) {
				var candidate receipt
				for page := 1; page <= 4; page++ {
					var list []receipt
					if err := a.githubActionRequest(ctx, tok, http.MethodGet, fmt.Sprintf("%s&page=%d", listURL, page), nil, &list); err != nil {
						return receipt{}, err
					}
					for _, v := range list {
						if r.Tool == "github.issue" && v.PullRequest != nil || !strings.Contains(v.Body, marker(r.ID)) {
							continue
						}
						if v.ID <= 0 || candidate.ID != 0 && candidate.ID != v.ID {
							return receipt{}, errors.New("No unique GitHub receipt was found")
						}
						candidate = v
					}
					if len(list) < 100 {
						return candidate, nil
					}
				}
				return receipt{}, errors.New("Could not establish GitHub receipt uniqueness within the search limit")
			}
			scanURL := func(skew time.Duration) string {
				since := url.QueryEscape(r.Started.Add(-skew).UTC().Format(time.RFC3339))
				return endpoint + "&since=" + since
			}
			lookup := endpoint
			if !r.Started.IsZero() {
				lookup = scanURL(2 * time.Minute)
			}
			candidate, err := findMarker(lookup)
			if !r.Started.IsZero() && err == nil && candidate.ID == 0 {
				// Keep unrelated history out of the fallback for a skewed provider clock.
				candidate, err = findMarker(scanURL(24 * time.Hour))
			}
			if err != nil {
				return effect{}, err
			}
			if ref := matchRef(candidate); ref != "" {
				return effect{ref, map[string]any{"verification": "Recovered the approved GitHub content", "url": sanitizeDisplayURL(candidate.HTMLURL)}, githubSource(candidate)}, nil
			}
		}
	}
	return effect{}, errors.New("Provider outcome could not be verified")
}

func readBounded(r io.Reader, n int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, n+1))
	if int64(len(b)) > n {
		return nil, errors.New("output exceeded limit")
	}
	return b, err
}
