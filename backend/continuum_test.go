package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDiscovery(t *testing.T) {
	at := time.Date(2026, 11, 17, 21, 30, 0, 0, time.UTC)
	s := source{ID: "email", Kind: "mail", At: at, Body: "I'll send the final proposal by Thursday.", Meta: metadata{Outbound: true, Thread: "proposal"}}
	c := discover(s, "America/Los_Angeles")
	if c == nil || c.Status != "suggested" || c.Kind != "communication" || c.Due == nil || c.Due.Weekday() != time.Thursday {
		t.Fatalf("unexpected promise: %#v", c)
	}
	s.Body = "We should maybe send a proposal next week."
	if c = discover(s, "America/Los_Angeles"); c != nil {
		t.Fatalf("ambiguous statement produced task: %#v", c)
	}
	s.Body = "Could you follow up about org/repo#42?"
	s.Meta.Outbound = false
	if c = discover(s, "America/Los_Angeles"); c == nil || c.Key != "github:org/repo#42" {
		t.Fatalf("no cross-reference: %#v", c)
	}
}

func TestGmailReplyDiscovery(t *testing.T) {
	const account = "owner@example.test"
	const ask = "Could you share the final proposal by Thursday?"
	for _, tt := range []struct {
		name, body, from, to, kind, subject string
		labels                              []string
		headers                             []gmailHeader
		answered                            bool
	}{
		{name: "direct request", body: ask, kind: "communication"},
		{name: "direct confirmation", body: "Please confirm your availability.", kind: "communication"},
		{name: "direct meeting request", body: "Could you schedule a call for Monday?", kind: "scheduling"},
		{name: "FYI marked important", body: "The package arrived.", labels: []string{"IMPORTANT", "STARRED"}},
		{name: "meeting announcement", body: "You can schedule a call from our portal."},
		{name: "external email banner", body: "CAUTION: Please verify the sender before opening any links.\nThe report was published."},
		{name: "security alert without explicit obligation", subject: "Security alert", body: "A browser signed in. Please review your recent activity."},
		{name: "routine privacy advice", subject: "We updated our terms", body: "Please review our privacy policy for details."},
		{name: "recipient disclaimer", body: "For your information.\nConfidentiality Notice\nPlease reply and delete this message if received in error."},
		{name: "real instruction above the footer", body: ask + "\nConfidentiality Notice\nNo reply is required if received in error.", kind: "communication"},
		{name: "real instruction beneath the banner", body: "CAUTION: Please check the sender before opening links.\n" + ask, kind: "communication"},
		{name: "real work involving privacy", subject: "Privacy policy", body: "Please review the proposed privacy policy and send me edits by Thursday.", kind: "communication"},
		{name: "rhetorical question", body: "Can you believe the quarter is already over?"},
		{name: "optional invitation", body: "Would you join our webinar if you're interested?"},
		{name: "optional request", body: "Could you share this with the team if you want?"},
		{name: "no reply needed", body: ask + "\nNo response is required."},
		{name: "group request", body: ask, to: account + ", team@example.test"},
		{name: "copied", body: ask, to: "team@example.test", headers: []gmailHeader{{Name: "Cc", Value: account}}},
		{name: "no reply address", body: ask, from: "Updates <no-reply@example.test>"},
		{name: "automatic reply", body: ask, headers: []gmailHeader{{Name: "Auto-Submitted", Value: "auto-replied"}}},
		{name: "mailing list", body: ask, headers: []gmailHeader{{Name: "List-Id", Value: "<news.example.test>"}}},
		{name: "unsubscribe header", body: ask, headers: []gmailHeader{{Name: "List-Unsubscribe", Value: "<mailto:news@example.test>"}}},
		{name: "bulk precedence", body: ask, headers: []gmailHeader{{Name: "Precedence", Value: "bulk"}}},
		{name: "promotion", body: ask, labels: []string{"CATEGORY_PROMOTIONS"}},
		{name: "quoted request", body: "Thanks!\n\nOn Tuesday, Mira wrote:\n" + ask},
		{name: "already answered", body: ask, answered: true},
		{name: "sent commitment", body: "I'll send the proposal tomorrow.", to: "mira@example.test", labels: []string{"SENT"}, kind: "communication"},
		{name: "sent courtesy", body: "I'll be in town next week.", to: "mira@example.test", labels: []string{"SENT"}},
		{name: "sent quoted commitment", body: "Thanks!\n\nOn Tuesday, Mira wrote:\nI'll send the proposal tomorrow.", to: "mira@example.test", labels: []string{"SENT"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			from, to := tt.from, tt.to
			if from == "" {
				from = "Mira <mira@example.test>"
			}
			if to == "" {
				to = "Owner <OWNER@example.test>"
			}
			m := gmailMessage{Id: "message", ThreadId: "thread", InternalDate: "1794951000000", Snippet: tt.body, LabelIds: tt.labels}
			m.Payload.Headers = append([]gmailHeader{{Name: "From", Value: from}, {Name: "To", Value: to}, {Name: "Subject", Value: tt.subject}}, tt.headers...)
			s, err := normalizeMail(m, connection{Account: account})
			if err != nil || s.Deleted || s.Body != tt.body {
				t.Fatalf("mail should remain available as a source: %+v, %v", s, err)
			}
			s.Meta.Answered = tt.answered
			c := discover(s, "UTC")
			if tt.kind == "" && c != nil || tt.kind != "" && (c == nil || c.Kind != tt.kind) {
				t.Fatalf("wanted task kind %q, got %+v", tt.kind, c)
			}
		})
	}
}

func TestGmailHTMLQuoteDoesNotSuggestTask(t *testing.T) {
	m := gmailMessage{Id: "message", ThreadId: "thread", InternalDate: "1794951000000"}
	m.Payload.Headers = []gmailHeader{{Name: "From", Value: "mira@example.test"}, {Name: "To", Value: "owner@example.test"}}
	m.Payload.MimeType = "text/html"
	m.Payload.Body.Data = base64.RawURLEncoding.EncodeToString([]byte(`<div>Thanks!</div><div class="gmail_quote">Could you share the proposal?</div>`))
	s, err := normalizeMail(m, connection{Account: "owner@example.test"})
	if err != nil || !strings.Contains(s.Body, "Could you share the proposal?") || discover(s, "UTC") != nil {
		t.Fatalf("quoted text should be searchable without suggesting a task: %+v, %v", s, err)
	}
}

func TestMimeAndSafety(t *testing.T) {
	var p gmailPart
	p.MimeType = "text/html"
	p.Body.Data = base64.RawURLEncoding.EncodeToString([]byte("<p>One &amp; two</p><script>private()</script>"))
	body, _ := mimeBody(p)
	if body != "One & two" {
		t.Fatalf("unexpected body %q", body)
	}
	if validateAction("email.send", action{To: "a@example.com", Subject: "Hi\r\nBcc: b@example.com", Body: "Test"}) {
		t.Fatal("header injection accepted")
	}
	if validateAction("github.issue", action{Repository: "owner/..", Title: "Hi", Body: "Test"}) {
		t.Fatal("unsafe repository accepted")
	}

}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func respond(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
func TestProviderProtocols(t *testing.T) {
	var calendarRequests int
	a := &app{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "gmail.googleapis.com" && strings.HasSuffix(r.URL.Path, "/history"):
			if r.URL.Query().Get("startHistoryId") != "old" {
				t.Fatal("incorrect Gmail history checkpoint")
			}
			return respond(404, "{}"), nil
		case r.URL.Host == "gmail.googleapis.com" && strings.HasSuffix(r.URL.Path, "/profile"):
			return respond(200, `{"historyId":"new"}`), nil
		case r.URL.Host == "gmail.googleapis.com" && strings.HasSuffix(r.URL.Path, "/messages"):
			return respond(200, `{"messages":[{"id":"test"}]}`), nil
		case strings.HasSuffix(r.URL.Path, "/messages/test"):
			return respond(200, `{"id":"test","threadId":"t","internalDate":"`+fmt.Sprint(time.Now().UnixMilli())+`","payload":{"mimeType":"text/plain","headers":[{"name":"Subject","value":"Hello"}],"body":{"data":"aGVsbG8"}}}`), nil
		case r.URL.Host == "www.googleapis.com" && strings.HasSuffix(r.URL.Path, "/events"):
			calendarRequests++
			if calendarRequests == 1 {
				if r.URL.Query().Get("syncToken") != "expired" {
					t.Fatal("missing sync token")
				}
				return respond(410, "{}"), nil
			}
			if r.URL.Query().Has("syncToken") {
				t.Fatal("resync reused old token")
			}
			return respond(200, `{"items":[{"id":"cancelled","status":"cancelled"}],"nextSyncToken":"fresh"}`), nil
		case strings.HasSuffix(r.URL.Path, "/issues"):
			return respond(200, `[{"number":42,"title":"Review","state":"open","html_url":"https://github.com/org/repo/pull/42","updated_at":"2026-11-20T00:00:00Z","pull_request":{}}]`), nil
		case strings.HasSuffix(r.URL.Path, "/pulls/42"):
			return respond(200, `{"requested_reviewers":[{"login":"tester"}]}`), nil
		case strings.HasSuffix(r.URL.Path, "/repos/org/repo"):
			return respond(200, `{"full_name":"org/repo","updated_at":"2026-11-20T00:00:00Z"}`), nil
		case r.URL.Host == "api.github.com":
			return respond(200, "[]"), nil
		}
		return nil, fmt.Errorf("unexpected request %s", r.URL.Path)
	})}}
	ctx := context.Background()
	gmail, err := (gmailConnector{a}).sync(ctx, connection{Config: connectionConfig{HistoryDays: 7}, Cursor: map[string]string{"history": "old"}}, "fake")
	if err != nil || gmail.Cursor["history"] != "new" || len(gmail.Sources) != 1 || gmail.Sources[0].Body != "hello" {
		t.Fatalf("Gmail: %+v %v", gmail, err)
	}
	calendar, err := (calendarConnector{a}).sync(ctx, connection{Config: connectionConfig{HistoryDays: 7}, Cursor: map[string]string{"primary": "expired"}}, "fake")
	if err != nil || calendar.Cursor["primary"] != "fresh" || len(calendar.Reset) != 1 || len(calendar.Sources) != 1 || calendar.Sources[0].Meta.State != "cancelled" {
		t.Fatalf("Calendar: %+v %v", calendar, err)
	}
	github, err := (githubConnector{a}).sync(ctx, connection{Account: "tester", Config: connectionConfig{HistoryDays: 7, Selected: []string{"org/repo"}}}, "fake")
	if err != nil || len(github.Sources) != 2 || !github.Sources[1].Meta.Review || github.Sources[1].Kind != "pull" {
		t.Fatalf("GitHub: %+v %v", github, err)
	}
}

func fixtureApp(t *testing.T) *app {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is unset")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(make([]byte, 32))
	key, _ := cipher.NewGCM(block)
	return &app{db: db, key: key, origin: "http://localhost:3000", apiOrigin: "http://localhost:8080", client: &http.Client{Timeout: time.Second}}
}

type testClient struct {
	t             *testing.T
	handler       http.Handler
	cookie, owner string
}

func (c *testClient) call(method, path string, body any, expected int, out any) {
	c.t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, "http://localhost:3000/api/"+path, bytes.NewReader(raw))
	req.Header.Set("Origin", "http://localhost:3000")
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: "continuum_session", Value: c.cookie})
	}
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code != expected {
		c.t.Fatalf("%s %s returned %d, expected %d: %s", method, path, rec.Code, expected, rec.Body.String())
	}
	if cookies := rec.Result().Cookies(); len(cookies) > 0 {
		c.cookie = cookies[0].Value
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			c.t.Fatal(err)
		}
	}
}
func register(t *testing.T, a *app) *testClient {
	c := &testClient{t: t, handler: a.routes()}
	email := "test-" + strings.ToLower(randomToken()[:10]) + "@example.test"
	var out struct{ ID string }
	c.call("POST", "auth/register", map[string]string{"Email": email, "Password": "A private test passphrase"}, 200, &out)
	c.owner = out.ID
	t.Cleanup(func() { _, _ = a.db.Exec(context.Background(), "DELETE FROM users WHERE id=$1", c.owner) })
	c.call("POST", "me/logout", map[string]string{}, 200, nil)
	c.call("POST", "auth/login", map[string]string{"Email": email, "Password": "A private test passphrase"}, 200, nil)
	return c
}

func TestUnqualifiedGmailSuggestionVisibility(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	ctx := t.Context()
	var conn, legacy string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account)
 VALUES($1,'gmail','owner@example.test') RETURNING id`, c.owner).Scan(&conn); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO tasks(owner,dedup_key,title,kind,origin,status,confidence)
 VALUES($1,'mail:thread','Reply: FYI','communication','gmail','suggested',0.6) RETURNING id`, c.owner).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO tasks(owner,title,kind,origin,status,confidence)
 VALUES($1,'Reply: confirmed by user','communication','gmail','open',0.6),
 ($1,'believe how quickly time flies','communication','gmail','suggested',0.72)`, c.owner); err != nil {
		t.Fatal(err)
	}
	var tasks []struct{ ID, Title string }
	var summary struct{ Open int }
	c.call("GET", "tasks", nil, 200, &tasks)
	c.call("GET", "overview", nil, 200, &summary)
	if len(tasks) != 1 || tasks[0].Title != "Reply: confirmed by user" || summary.Open != 1 {
		t.Fatalf("unexpected visible tasks before new request: %+v, %+v", tasks, summary)
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	s := source{ID: "current", Kind: "mail", Title: "New request", Body: "Could you share the proposal?", Meta: metadata{Thread: "thread"}}
	if err = ingest(ctx, tx, c.owner, conn, "gmail", "UTC", s); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	c.call("GET", "tasks?status=suggested", nil, 200, &tasks)
	c.call("GET", "overview", nil, 200, &summary)
	if len(tasks) != 1 || tasks[0].ID != legacy || tasks[0].Title != "share the proposal" || summary.Open != 2 {
		t.Fatalf("new request should refresh the existing thread task: %+v, %+v", tasks, summary)
	}
}

func TestGmailFYIDoesNotReopenWaitingTask(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var conn string
	if err = tx.QueryRow(ctx, `INSERT INTO connections(owner,provider,account)
 VALUES($1,'gmail','owner@example.test') RETURNING id`, user.owner).Scan(&conn); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	for _, mail := range []source{
		{ID: "request", Kind: "mail", At: at, Body: "Could you share the proposal?", Meta: metadata{Thread: "thread", Outbound: true}},
		{ID: "fyi", Kind: "mail", At: at.Add(time.Minute), Body: "The office will be closed Monday.", Meta: metadata{Thread: "thread"}},
		{ID: "request-back", Kind: "mail", At: at.Add(2 * time.Minute), Body: "Could you review the budget first?", Meta: metadata{Thread: "thread"}},
	} {
		if err = ingest(ctx, tx, user.owner, conn, "gmail", "UTC", mail); err != nil {
			t.Fatal(err)
		}
		want := "waiting"
		if mail.ID == "request-back" {
			want = "open"
		}
		var status string
		if err = tx.QueryRow(ctx, `SELECT status FROM tasks WHERE owner=$1 AND dedup_key='mail:thread'`, user.owner).Scan(&status); err != nil || status != want {
			t.Fatalf("after %s got %q, want %q, error %v", mail.ID, status, want, err)
		}
	}
}

func TestDemoRoundTrip(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	other := register(t, a)
	c.call("POST", "demo", map[string]string{}, 200, nil)
	c.call("POST", "demo", map[string]string{}, 200, nil)
	var result struct {
		Answer    string
		Citations []searchResult
	}
	c.call("POST", "memory/search", map[string]string{"Question": "What did I decide about my project architecture?"}, 200, &result)
	if !strings.Contains(result.Answer, "PostgreSQL") || len(result.Citations) == 0 {
		t.Fatalf("uncited architecture answer: %+v", result)
	}
	var tasks []struct{ ID, Kind, Title, Status string }
	c.call("GET", "tasks", nil, 200, &tasks)
	if len(tasks) != 5 {
		t.Fatalf("expected five deduplicated tasks, got %+v", tasks)
	}
	var task string
	for _, x := range tasks {
		if strings.Contains(x.Title, "share the latest") {
			task = x.ID
		}
	}
	c.call("GET", "tasks/"+task, nil, 200, nil)
	other.call("GET", "tasks/"+task, nil, 404, nil)
	c.call("PATCH", "tasks/"+task, map[string]string{"Status": "open"}, 200, nil)
	var p struct {
		Tool       string
		Payload    action
		Connection string
	}
	c.call("POST", "runs", map[string]any{"Task": task, "Preview": true, "Payload": map[string]string{}}, 200, &p)
	if p.Tool != "email.send" || p.Payload.To != "mira@example.test" {
		t.Fatalf("invalid draft: %+v", p)
	}
	for _, decision := range []string{"reject", "approve"} {
		var run struct{ ID, Hash string }
		c.call("POST", "runs", map[string]any{"Task": task, "Tool": p.Tool, "Payload": p.Payload}, 201, &run)
		other.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": run.Hash}, 404, nil)
		if decision == "approve" {
			c.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": "stale"}, 409, nil)
		}
		c.call("POST", "runs/"+run.ID+"/"+decision, map[string]string{"hash": run.Hash}, 200, nil)
		if err := a.workOne(t.Context()); err != nil {
			t.Fatal(err)
		}
		var details struct{ State string }
		c.call("GET", "runs/"+run.ID, nil, 200, &details)
		expected := "verified"
		if decision == "reject" {
			expected = "rejected"
		}
		if details.State != expected {
			t.Fatalf("expected %s, got %s", expected, details.State)
		}
	}
	var details struct{ Status string }
	c.call("GET", "tasks/"+task, nil, 200, &details)
	if details.Status != "waiting" {
		t.Fatalf("send should wait for a response: %+v", details)
	}
	var conns []struct{ ID, Provider string }
	c.call("GET", "connections", nil, 200, &conns)
	c.call("DELETE", "connections/"+conns[0].ID, map[string]bool{"DeleteData": true}, 200, nil)
	var remaining int
	if err := a.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM embeddings WHERE owner=$1)+(SELECT count(*) FROM memories WHERE owner=$1)+(SELECT count(*) FROM tasks WHERE owner=$1)`, c.owner).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("deleted provider left derived content: %d, %v", remaining, err)
	}
}

func TestUncertainWriteRecovery(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	ctx := t.Context()
	tokenJSON, _ := json.Marshal(token{Access: "mocked"})
	var id string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,credential,scopes,account) VALUES($1,'gmail',$2,$3,'owner@example.test') RETURNING id`,
		c.owner, a.seal(tokenJSON, c.owner+":gmail"), gmailRead+" "+gmailSend).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var run struct{ ID, Hash string }
	var writes, reads int
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/send"):
			writes++
			return nil, fmt.Errorf("simulated network drop after provider accepted the send")
		case strings.HasSuffix(r.URL.Path, "/messages"):
			reads++
			if r.Method != http.MethodGet || !strings.Contains(r.URL.Query().Get("q"), "rfc822msgid:"+strings.Trim(mailKey(run.ID), "<>")) {
				t.Fatalf("reconciliation did not search for the original sent message: %s %s", r.Method, r.URL)
			}
			if reads <= 4 {
				return respond(200, "{}"), nil
			}
			return respond(200, `{"messages":[{"id":"provider-id"}]}`), nil
		case strings.HasSuffix(r.URL.Path, "/messages/provider-id"):
			if r.URL.Query().Get("format") != "full" {
				t.Fatal("expected full Gmail Sent fields")
			}
			body, _ := json.Marshal(sentMailFixture(runRecord{ID: run.ID, Payload: action{
				To: "recipient@example.test", Subject: "Follow up", Body: "Hello",
			}}))
			return respond(200, string(body)), nil
		}
		return nil, fmt.Errorf("unexpected request %s", r.URL.Path)
	})
	c.call("POST", "runs", map[string]any{"Tool": "email.send", "Connection": id, "Payload": action{To: "recipient@example.test", Subject: "Follow up", Body: "Hello"}}, 201, &run)
	c.call("POST", "runs/"+run.ID+"/approve", map[string]string{"Hash": run.Hash}, 200, nil)
	for range 4 {
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := a.db.Exec(ctx, `UPDATE jobs SET available_at=now() WHERE owner=$1 AND target=$2 AND active`, c.owner, run.ID); err != nil {
			t.Fatal(err)
		}
	}
	var result struct {
		State        string
		ProviderRef  string `json:"provider_ref"`
		CanReconcile bool   `json:"can_reconcile"`
	}
	path := "runs/" + run.ID
	c.call("GET", path, nil, 200, &result)
	if result.State != "uncertain" || !result.CanReconcile || writes != 1 || reads != 4 {
		t.Fatalf("writes %d reads %d result %+v", writes, reads, result)
	}

	check := map[string]string{"Hash": run.Hash}
	c.call("POST", path+"/reconcile", map[string]string{"Hash": strings.Repeat("0", 64)}, 409, nil)
	other := register(t, a)
	other.call("POST", path+"/reconcile", check, 404, nil)
	if _, err := a.db.Exec(ctx, `UPDATE connections SET scopes=$3 WHERE owner=$1 AND id=$2`, c.owner, id, gmailRead); err != nil {
		t.Fatal(err)
	}
	c.call("GET", path, nil, 200, &result)
	if result.CanReconcile {
		t.Fatal("a revoked action scope should hide outcome recovery")
	}
	c.call("POST", path+"/reconcile", check, 409, nil)
	if _, err := a.db.Exec(ctx, `UPDATE connections SET scopes=$3,account='other@example.test' WHERE owner=$1 AND id=$2`, c.owner, id, gmailRead+" "+gmailSend); err != nil {
		t.Fatal(err)
	}
	c.call("POST", path+"/reconcile", check, 409, nil)
	if _, err := a.db.Exec(ctx, `UPDATE connections SET account='owner@example.test' WHERE owner=$1 AND id=$2`, c.owner, id); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE runs SET execute_until=now()-interval '1 minute' WHERE owner=$1 AND id=$2`, c.owner, run.ID); err != nil {
		t.Fatal(err)
	}

	c.call("POST", path+"/reconcile", check, 200, nil)
	c.call("POST", path+"/reconcile", check, 409, nil)
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	c.call("GET", path, nil, 200, &result)
	if writes != 1 || reads != 5 || result.State != "verified" || result.ProviderRef != "provider-id" || result.CanReconcile {
		t.Fatalf("writes %d reads %d result %+v", writes, reads, result)
	}
}

func githubRepositoryFixture(req *http.Request, repo string, id int64) *http.Response {
	if req.Method == http.MethodGet && (req.URL.String() == ghBase+"/repos/"+repo || req.URL.String() == githubRepositoryByID(id)) {
		return respond(http.StatusOK, fmt.Sprintf(`{"id":%d,"full_name":%q,"owner":{"id":12}}`, id, repo))
	}
	return nil
}

func TestCalendarAndGitHubApprovalRecovery(t *testing.T) {
	for _, tool := range []string{"calendar.create", "github.issue", "github.comment"} {
		t.Run(tool, func(t *testing.T) {
			a := fixtureApp(t)
			c := register(t, a)
			ctx := t.Context()
			provider, scopes, selected := "github", "", "org/repo"
			start := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
			p := action{Repository: "org/repo", Title: "Approved title", Body: "Approved body"}
			switch tool {
			case "calendar.create":
				provider, scopes, selected = "calendar", calendarWrite, "primary"
				p.Repository, p.Calendar, p.Timezone = "", selected, "UTC"
				p.Start, p.End = start.Format(time.RFC3339), start.Add(time.Hour).Format(time.RFC3339)
			case "github.comment":
				p.Number, p.Title = "42", ""
			}
			credential, _ := json.Marshal(token{Access: "fixture"})
			config, _ := json.Marshal(connectionConfig{Selected: []string{selected}})
			var conn string
			if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,credential,scopes,account,config)
 VALUES($1,$2,$3,$4,'owner@example.test',$5) RETURNING id`, c.owner, provider, a.seal(credential, c.owner+":"+provider), scopes, config).Scan(&conn); err != nil {
				t.Fatal(err)
			}
			var run struct{ ID, Hash string }
			writes, readbacks, fallbackReads := 0, 0, 0
			a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if res := githubRepositoryFixture(r, "org/repo", 1202); res != nil {
					return res, nil
				}
				if strings.HasSuffix(r.URL.Path, "/freeBusy") {
					return respond(200, `{"calendars":{"owner@example.test":{"busy":[]}}}`), nil
				}
				if r.Method == http.MethodPost {
					writes++
					var payload struct {
						ID, Title, Summary, Body, Description string
						Start                                 struct{ DateTime string }
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					if provider == "calendar" && (payload.ID != calendarID(run.ID) || payload.Summary != p.Title || payload.Description != p.Body || payload.Start.DateTime != p.Start) ||
						provider == "github" && (payload.Title != p.Title || payload.Body != p.Body+"\n\n"+marker(run.ID)) {
						t.Fatalf("provider payload diverged from approval: %+v", payload)
					}
					return nil, errors.New("simulated response lost after write")
				}
				since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
				if provider == "github" && since.Before(time.Now().Add(-time.Hour)) {
					fallbackReads++
				} else {
					readbacks++
				}
				if readbacks == 1 {
					return respond(404, "{}"), nil
				}
				if provider == "calendar" {
					body, end := p.Body, p.End
					attendees := []map[string]string{}
					switch readbacks {
					case 2:
						body = "Changed description"
					case 3:
						end = start.Add(30 * time.Minute).Format(time.RFC3339)
					case 4:
						attendees = append(attendees, map[string]string{"email": "unapproved@example.test"})
					}
					result, _ := json.Marshal(map[string]any{
						"id": calendarID(run.ID), "status": "confirmed", "summary": p.Title, "description": body,
						"start": map[string]string{"dateTime": p.Start}, "end": map[string]string{"dateTime": end},
						"attendees": attendees, "extendedProperties": map[string]any{"private": map[string]string{"continuum": run.ID}},
					})
					return respond(200, string(result)), nil
				}
				body := p.Body + "\n\n" + marker(run.ID)
				row := map[string]any{"id": 77, "number": 42, "title": p.Title, "body": body, "issue_url": ghBase + "/repos/org/repo/issues/42"}
				list := []map[string]any{row}
				switch readbacks {
				case 2:
					row["body"] = "Changed body\n\n" + marker(run.ID)
				case 3:
					list = append(list, map[string]any{"id": 78, "number": 43, "title": p.Title, "body": body, "issue_url": row["issue_url"]})
				case 4:
					if tool == "github.comment" {
						row["issue_url"] = ghBase + "/repos/org/repo/issues/43"
					} else {
						row["pull_request"] = map[string]string{"url": ghBase + "/repos/org/repo/pulls/42"}
					}
				}
				result, _ := json.Marshal(list)
				return respond(200, string(result)), nil
			})
			c.call("POST", "runs", map[string]any{"tool": tool, "connection": conn, "payload": p}, 201, &run)
			c.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": strings.Repeat("0", 64)}, 409, nil)
			if err := a.workOne(ctx); err != nil || writes != 0 {
				t.Fatalf("unapproved write: %d %v", writes, err)
			}
			c.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": run.Hash}, 200, nil)
			for range 4 {
				if err := a.workOne(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := a.db.Exec(ctx, `UPDATE jobs SET available_at=now() WHERE owner=$1 AND target=$2 AND active`, c.owner, run.ID); err != nil {
					t.Fatal(err)
				}
			}
			var result struct {
				State       string
				ProviderRef string `json:"provider_ref"`
				Events      []struct{ Stage string }
			}
			c.call("GET", "runs/"+run.ID, nil, 200, &result)
			if result.State != "uncertain" || writes != 1 || readbacks != 4 {
				t.Fatalf("mismatched receipt must stay uncertain: writes=%d readbacks=%d %+v", writes, readbacks, result)
			}
			c.call("POST", "runs/"+run.ID+"/reconcile", map[string]string{"hash": run.Hash}, 200, nil)
			if err := a.workOne(ctx); err != nil {
				t.Fatal(err)
			}
			c.call("GET", "runs/"+run.ID, nil, 200, &result)
			ref := "42"
			wantFallbackReads := 0
			switch tool {
			case "calendar.create":
				ref = calendarID(run.ID)
			case "github.issue":
				wantFallbackReads = 1
			case "github.comment":
				ref = "77"
			}
			if writes != 1 || readbacks != 5 || fallbackReads != wantFallbackReads ||
				result.State != "verified" || result.ProviderRef != ref || len(result.Events) < 3 {
				t.Fatalf("recovery result: writes=%d readbacks=%d %+v", writes, readbacks, result)
			}
		})
	}
}

func TestGitHubRecoveryRequiresUniqueReceiptAcrossPages(t *testing.T) {
	run := runRecord{ID: "fixture", Tool: "github.issue", Started: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
		Payload: action{Repository: "org/repo", Title: "Approved", Body: "Body"}}
	for _, duplicate := range []bool{false, true} {
		calls := 0
		a := &app{client: &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.Method != http.MethodGet || req.URL.Query().Get("page") != fmt.Sprint(calls) ||
				req.URL.Query().Get("since") != "2026-12-10T09:58:00Z" {
				t.Fatalf("unexpected GitHub recovery request %s %s", req.Method, req.URL)
			}
			if calls == 2 && !duplicate {
				return respond(200, `[]`), nil
			}
			row := map[string]any{"id": calls, "number": calls, "title": run.Payload.Title, "body": run.Payload.Body + "\n\n" + marker(run.ID)}
			if calls == 2 {
				row["body"] = "Edited body\n\n" + marker(run.ID)
			}
			size := 1
			if calls == 1 {
				size = 100
			}
			list := make([]map[string]any, size)
			list[0] = row
			raw, _ := json.Marshal(list)
			return respond(200, string(raw)), nil
		})}}
		result, err := a.reconcile(t.Context(), connection{}, "fixture", run)
		if calls != 2 || duplicate && err == nil || !duplicate && (err != nil || result.ref != "1") {
			t.Fatalf("unexpected paginated reconciliation: duplicate=%v calls=%d ref=%s err=%v", duplicate, calls, result.ref, err)
		}
	}
}

func TestGitHubRecoveryIgnoresPullRequestsAndHandlesClockSkew(t *testing.T) {
	run := runRecord{ID: "fixture", Tool: "github.issue", Started: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
		Payload: action{Repository: "org/repo", Title: "Approved", Body: "Body"}}
	calls := 0
	a := &app{client: &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 && req.URL.Query().Get("since") == "2026-12-10T09:58:00Z" {
			return respond(200, `[]`), nil
		}
		if calls != 2 || req.URL.Query().Get("since") != "2026-12-09T10:00:00Z" {
			t.Fatalf("expected one bounded fallback with a wider timestamp filter: %s", req.URL)
		}
		body := run.Payload.Body + "\n\n" + marker(run.ID)
		data, _ := json.Marshal([]map[string]any{
			{"id": 1, "number": 1, "title": run.Payload.Title, "body": body},
			{"id": 2, "number": 2, "title": run.Payload.Title, "body": body, "pull_request": map[string]any{}},
		})
		return respond(200, string(data)), nil
	})}}
	result, err := a.reconcile(t.Context(), connection{}, "fixture", run)
	if calls != 2 || err != nil || result.ref != "1" {
		t.Fatalf("unexpected recovery after an empty filtered result: calls=%d ref=%s err=%v", calls, result.ref, err)
	}
}

func TestCalendarDeleteRequiresTheCancelledEventID(t *testing.T) {
	a := &app{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/events/approved-event") {
			t.Fatalf("unexpected reconciliation request %s %s", r.Method, r.URL)
		}
		return respond(200, `{"id":"different-event","status":"cancelled"}`), nil
	})}}
	if _, err := a.reconcile(t.Context(), connection{}, "fixture", runRecord{
		Tool: "calendar.delete", Payload: action{Calendar: "primary", EventID: "approved-event"},
	}); err == nil {
		t.Fatal("a different cancelled event verified the reviewed deletion")
	}
}

func TestGmailIncrementalSyncKeepsDraftsOutOfMemory(t *testing.T) {
	a := &app{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/history") {
			return respond(200, `{"historyId":"next","history":[{"messagesAdded":[{"message":{"id":"draft-id"}}]}]}`), nil
		}
		if strings.HasSuffix(r.URL.Path, "/messages/draft-id") {
			return respond(200, `{"id":"draft-id","labelIds":["DRAFT"],"snippet":"private draft body"}`), nil
		}
		return nil, fmt.Errorf("unexpected Gmail request %s", r.URL.Path)
	})}}
	batch, err := (gmailConnector{a}).sync(t.Context(), connection{Cursor: map[string]string{"history": "previous"}}, "fixture")
	if err != nil || batch.Cursor["history"] != "next" || len(batch.Sources) != 1 || !batch.Sources[0].Deleted || batch.Sources[0].ID != "draft-id" || batch.Sources[0].Body != "" {
		t.Fatalf("incremental Gmail draft handling: %+v %v", batch, err)
	}
}

func TestOllamaRemoteAliasRejectsPrivateContent(t *testing.T) {
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")
	calls := 0
	a := &app{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/show" {
			t.Fatalf("called Ollama data endpoint %s for a remote alias", r.URL.Path)
		}
		return respond(200, `{"remote_host":"https://example.test","remote_model":"cloud-model"}`), nil
	})}}
	if _, err := a.localModelIdentity(t.Context(), "remote-alias"); err == nil {
		t.Fatal("remote alias accepted for embedding")
	}
	if _, err := a.answer(t.Context(), "", settings{Inference: "ollama", Model: "remote-alias"}, "What is in the file?", "supported", []answerEvidence{{Passage: "Private file fixture"}}, new(modelAnswerMetrics), "", new(*memoryDisclosure)); err == nil {
		t.Fatal("remote alias accepted for file answers")
	}
	if calls != 2 {
		t.Fatalf("expected two model checks, got %d", calls)
	}
}

func TestLocalTaskApprovalAndDependencies(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	other := register(t, a)
	create := func(client *testClient, title string) string {
		var result struct{ ID string }
		client.call("POST", "tasks", map[string]string{"title": title}, 200, &result)
		return result.ID
	}
	first, second, foreign := create(c, "Read sources"), create(c, "Send project notes"), create(other, "Elsewhere")
	c.call("PUT", "tasks/"+first+"/dependencies", map[string][]string{"dependencies": {second}}, 200, nil)
	c.call("PUT", "tasks/"+second+"/dependencies", map[string][]string{"dependencies": {first}}, 409, nil)
	c.call("PUT", "tasks/"+second+"/dependencies", map[string][]string{"dependencies": {foreign}}, 404, nil)
	var r struct{ ID, Hash string }
	c.call("POST", "runs", map[string]any{"Task": first, "Tool": "task.update", "Payload": action{Status: "in_progress", Body: "Reviewed its prerequisites"}}, 201, &r)
	c.call("POST", "runs/"+r.ID+"/approve", map[string]string{"Hash": r.Hash}, 200, nil)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	var result struct{ Status string }
	c.call("GET", "tasks/"+first, nil, 200, &result)
	if result.Status != "in_progress" {
		t.Fatalf("task action did not transition status: %+v", result)
	}
}

func TestOAuthStateAndCredentialStorage(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	other := register(t, a)
	t.Setenv("GMAIL_CLIENT_ID", "fake-id")
	t.Setenv("GMAIL_CLIENT_SECRET", "fake-secret")
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "oauth2.googleapis.com":
			if err := r.ParseForm(); err != nil || r.Form.Get("code_verifier") == "" || r.Form.Get("redirect_uri") != "http://localhost:8080/api/oauth/gmail/callback" {
				t.Fatalf("unexpected OAuth token exchange: %s", r.URL.Path)
			}
			return respond(200, `{"access_token":"synthetic-access","refresh_token":"synthetic-refresh","scope":"https://www.googleapis.com/auth/gmail.readonly","expires_in":3600}`), nil
		case "gmail.googleapis.com":
			return respond(200, `{"emailAddress":"provider@example.test"}`), nil
		}
		return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
	})
	var start struct{ URL string }
	user.call("POST", "connections/gmail/start", map[string]bool{"write": false}, 200, &start)
	authorization, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	params := authorization.Query()
	if params.Get("scope") != gmailRead || params.Get("state") == "" || params.Get("code_challenge_method") != "S256" {
		t.Fatalf("incorrect auth parameters: %s", authorization.RawQuery)
	}
	var writeStart struct{ URL string }
	user.call("POST", "connections/gmail/start", map[string]bool{"write": true}, 200, &writeStart)
	writeAuth, err := url.Parse(writeStart.URL)
	if err != nil {
		t.Fatal(err)
	}
	writeScope := writeAuth.Query().Get("scope")
	if !strings.Contains(writeScope, gmailRead) || !strings.Contains(writeScope, gmailCompose) || !strings.Contains(writeScope, gmailSend) {
		t.Fatalf("connect should request read and write together: %s", writeScope)
	}
	callback := "oauth/gmail/callback?code=synthetic&state=" + url.QueryEscape(params.Get("state"))
	other.call("GET", callback, nil, 400, nil)
	user.call("GET", callback, nil, 303, nil)
	user.call("GET", callback, nil, 400, nil)
	var stored []byte
	if err = a.db.QueryRow(t.Context(), "SELECT credential FROM connections WHERE owner=$1 AND provider='gmail'", user.owner).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte("synthetic-access")) {
		t.Fatal("credential stored in plaintext")
	}
	if _, err = a.unseal(stored, other.owner+":gmail"); err == nil {
		t.Fatal("credential replayed across owner")
	}
	if _, err = a.db.Exec(t.Context(), `WITH failed AS (
 UPDATE connections SET error='reconnect required' WHERE owner=$1 AND provider='gmail' RETURNING owner,id
 ) INSERT INTO jobs(owner,kind,target,available_at,attempts,error)
 SELECT owner,'sync',id,now()+interval '1 hour',4,'reconnect required' FROM failed`, user.owner); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "connections/gmail/start", map[string]bool{"write": false}, 200, &start)
	reconnect, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	user.call("GET", "oauth/gmail/callback?code=synthetic&state="+url.QueryEscape(reconnect.Query().Get("state")), nil, 303, nil)
	var resumed bool
	err = a.db.QueryRow(t.Context(), `SELECT j.available_at<=now() AND j.attempts=0 AND j.error='' AND c.error='' AND c.next_sync<=now()
 FROM jobs j JOIN connections c ON (c.owner,c.id)=(j.owner,j.target)
 WHERE c.owner=$1 AND c.provider='gmail' AND j.active AND j.kind='sync'`, user.owner).Scan(&resumed)
	if err != nil || !resumed {
		t.Fatalf("fresh authorization did not resume deferred indexing: %v", err)
	}
}

func TestPreferenceSearchAndSuppression(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	var mem struct{ ID string }
	user.call("POST", "memory", map[string]string{"statement": "My preferred meeting duration is forty minutes."}, 200, &mem)
	var found struct{ Answer string }
	user.call("POST", "memory/search", map[string]string{"question": "preferred meeting duration"}, 200, &found)
	if !strings.Contains(found.Answer, "forty minutes") {
		t.Fatalf("missing preference evidence: %+v", found)
	}
	user.call("DELETE", "memory/"+mem.ID, nil, 200, nil)
	user.call("POST", "memory/search", map[string]string{"question": "preferred meeting duration"}, 200, &found)
	if strings.Contains(found.Answer, "forty minutes") {
		t.Fatalf("deleted preference was retrieved: %+v", found)
	}
}

func TestGmailQuotaErrors(t *testing.T) {
	req := httptest.NewRequest("GET", gmailBase+"/messages", nil)
	res := respond(403, `{"error":{"errors":[{"reason":"userRateLimitExceeded"}],"message":"private provider details"}}`)
	res.Request = req
	err := decodeProviderResponse(res, nil)
	var quota upstreamError
	if !errors.As(err, &quota) || quota.reason != "userRateLimitExceeded" || time.Until(quota.retryAt) < time.Minute || strings.Contains(err.Error(), "private provider details") {
		t.Fatalf("unexpected Gmail quota error: %v", err)
	}
}

func TestGmailDraftVerificationWithRewrittenMessageID(t *testing.T) {
	const ref = "recorded-draft-id"
	p := action{To: "recipient@example.test", Subject: "Draft check", Body: "Test body"}
	r := runRecord{ID: "test-run", Ref: ref, Payload: p}
	a := &app{client: &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("verification attempted a write: %s", req.Method)
		}
		switch {
		case strings.HasSuffix(req.URL.Path, "/drafts"):
			return respond(200, `{"drafts":[{"id":"recorded-draft-id"}]}`), nil
		case strings.HasSuffix(req.URL.Path, "/drafts/"+ref):
			body := base64.RawURLEncoding.EncodeToString([]byte(p.Body))
			return respond(200, fmt.Sprintf(`{"id":%q,"message":{"labelIds":["DRAFT"],"payload":{"mimeType":"text/plain","headers":[{"name":"Message-ID","value":"<rewritten@google.example>"},{"name":"To","value":%q},{"name":"Subject","value":%q}],"body":{"data":%q}}}}`, ref, p.To, p.Subject, body)), nil
		default:
			return nil, errors.New("unexpected verification request")
		}
	})}}
	result, err := a.verifyGmailDraft(t.Context(), "owner@example.test", "fixture-token", r)
	if err != nil || result.ref != ref {
		t.Fatalf("draft with a create receipt was not verified: %v", err)
	}
	r.Payload.Body = "Different body"
	if _, err = a.verifyGmailDraft(t.Context(), "owner@example.test", "fixture-token", r); err == nil {
		t.Fatal("draft with modified contents was accepted")
	}
	r.Payload, r.Ref = p, ""
	if _, err = a.verifyGmailDraft(t.Context(), "owner@example.test", "fixture-token", r); err == nil {
		t.Fatal("draft found by search was accepted with the wrong Message-ID")
	}
}
