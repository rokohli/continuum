//go:build linux

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type fixtureWorkflow struct {
	ID, Hash, State string
	Version         int
	Planning        int  `json:"planning_ms"`
	Calls           int  `json:"model_calls"`
	Tokens          *int `json:"model_tokens"`
	Evidence        map[string]any
	Steps           []struct {
		ID, State, Tool string
		RecoveryChecks  int `json:"workflow_retries"`
		Payload         action
		Outcome         map[string]any
		Started         time.Time `json:"started_at"`
		Finished        time.Time `json:"finished_at"`
	}
}

type personalFixture struct {
	calendarReceipt                           map[string]any
	t                                         *testing.T
	a                                         *app
	user                                      *testClient
	root, files, event, calendarTitle         string
	writes, reads, drafts                     int
	failWrite, dropWrite, hideEvent, conflict bool
}

func newPersonalFixture(t *testing.T) *personalFixture {
	t.Helper()
	a := fixtureApp(t)
	user := register(t, a)
	f := &personalFixture{t: t, a: a, user: user, root: t.TempDir()}
	t.Setenv("CONTINUUM_FILES_OWNER", user.owner)
	t.Setenv("CONTINUUM_FILES_PATH", f.root)
	t.Setenv("CONTINUUM_FILES_ENABLE_WRITES", "1")
	for _, dir := range []string{"work", "archive", "private"} {
		f.check(os.Mkdir(filepath.Join(f.root, dir), 0700))
	}
	f.files = f.connection("files", "", []string{"work", "archive", "private"})
	f.grant(map[string]bool{"work": true, "archive": false})
	f.connection("calendar", calendarWrite, []string{"primary"})
	f.connection("gmail", gmailCompose, nil)
	a.client.Transport = transport(f.provider)
	return f
}

func (f *personalFixture) check(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}
func (f *personalFixture) connection(provider, scopes string, selected []string) string {
	f.t.Helper()
	credential, _ := json.Marshal(token{Access: "fixture"})
	cfg, _ := json.Marshal(connectionConfig{Selected: selected})
	var id string
	f.check(f.a.db.QueryRow(f.t.Context(), `INSERT INTO connections(owner,provider,credential,scopes,account,config)
 VALUES($1,$2,$3,$4,'owner@example.test',$5) RETURNING id`, f.user.owner, provider,
		f.a.seal(credential, f.user.owner+":"+provider), scopes, cfg).Scan(&id))
	return id
}
func (f *personalFixture) grant(folders map[string]bool) {
	f.t.Helper()
	f.user.call("PUT", "connections/files/permissions", map[string]any{"folders": folders}, 200, nil)
}
func (f *personalFixture) plan(steps ...workflowStepInput) fixtureWorkflow {
	f.t.Helper()
	return f.request(workflowInput{Goal: "Prepare the Atlas project review", Steps: steps})
}
func (f *personalFixture) request(input workflowInput) fixtureWorkflow {
	f.t.Helper()
	var p fixtureWorkflow
	f.user.call("POST", "workflows", input, 201, &p)
	return p
}
func (f *personalFixture) load(p fixtureWorkflow, want string, states ...string) fixtureWorkflow {
	f.t.Helper()
	var out fixtureWorkflow
	f.user.call("GET", "workflows/"+p.ID, nil, 200, &out)
	if out.State != want {
		f.t.Fatalf("workflow state %q, want %q. Steps: %+v", out.State, want, out.Steps)
	}
	var got []string
	for _, step := range out.Steps {
		got = append(got, step.State)
	}
	if !slices.Equal(got, states) {
		f.t.Fatalf("workflow steps %v, want %v. Steps: %+v", got, states, out.Steps)
	}
	return out
}
func (f *personalFixture) decide(p fixtureWorkflow, decision string, status int) {
	f.user.call("POST", "workflows/"+p.ID+"/"+decision, map[string]any{"hash": p.Hash, "version": p.Version}, status, nil)
}
func (f *personalFixture) work() {
	f.t.Helper()
	f.check(f.a.workOne(f.t.Context()))
}
func (f *personalFixture) provider(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/freeBusy") {
		busy := "[]"
		if f.conflict {
			busy = `[{"start":"2030-04-01T15:00:00Z","end":"2030-04-01T15:30:00Z"}]`
		}
		return respond(200, `{"calendars":{"owner@example.test":{"busy":`+busy+`}}}`), nil
	}
	if r.URL.Host == "gmail.googleapis.com" {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/drafts"):
			f.drafts++
			var raw struct {
				Message struct{ Raw, ThreadID string }
			}
			f.check(json.NewDecoder(r.Body).Decode(&raw))
			wire, err := base64.RawURLEncoding.DecodeString(raw.Message.Raw)
			f.check(err)
			if !strings.Contains(string(wire), "To: recipient@example.test") {
				f.t.Fatal("wrong Gmail recipient")
			}
			f.event = string(wire)
			return respond(200, `{"id":"draft-1"}`), nil
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/drafts/draft-1"):
			message, err := readFixtureMail(f.event)
			f.check(err)
			headers := []gmailHeader{{Name: "Message-ID", Value: message["Message-Id"]}, {Name: "Subject", Value: message["Subject"]}, {Name: "To", Value: message["To"]}, {Name: "In-Reply-To", Value: message["In-Reply-To"]}}
			data, _ := json.Marshal(map[string]any{"id": "draft-1", "message": map[string]any{"threadId": "mail-thread", "labelIds": []string{"DRAFT"}, "payload": map[string]any{
				"mimeType": "text/plain", "headers": headers, "body": map[string]string{"data": base64.RawURLEncoding.EncodeToString([]byte(message["Body"]))},
			}}})
			return respond(200, string(data)), nil
		}
	}
	if r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com" {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events") {
			var payload map[string]any
			f.check(json.NewDecoder(r.Body).Decode(&payload))
			title := f.calendarTitle
			if title == "" {
				title = "Review Atlas"
			}
			if payload["summary"] != title {
				f.t.Fatalf("calendar details changed: %+v", payload)
			}
			if f.failWrite {
				return respond(400, `{"error":{"message":"fixture rejected"}}`), nil
			}
			f.writes++
			f.event = payload["extendedProperties"].(map[string]any)["private"].(map[string]any)["continuum"].(string)
			f.calendarReceipt = payload
			f.calendarReceipt["status"] = "confirmed"
			if calendarID(f.event) != payload["id"] {
				f.t.Fatal("calendar idempotency key changed")
			}
			if f.dropWrite {
				return nil, errors.New("fixture dropped response after event creation")
			}
			return respond(200, fmt.Sprintf(`{"id":%q}`, payload["id"])), nil
		}
		if r.Method == http.MethodGet && f.event != "" && strings.HasSuffix(r.URL.Path, "/events/"+calendarID(f.event)) {
			f.reads++
			if f.hideEvent {
				return respond(404, `{"error":{"message":"fixture read-back unavailable"}}`), nil
			}
			raw, _ := json.Marshal(f.calendarReceipt)
			return respond(200, string(raw)), nil
		}
	}
	return nil, fmt.Errorf("unexpected fixture provider call %s %s", r.Method, r.URL.Path)
}

func documentStep(tool, name, body string) workflowStepInput {
	return workflowStepInput{Tool: tool, Payload: action{File: &fileAction{Path: name}, Body: body}}
}
func eventStep() workflowStepInput {
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	return workflowStepInput{Tool: "calendar.create", Payload: action{Title: "Review Atlas", Calendar: "primary", Timezone: "UTC",
		Start: start.Format(time.RFC3339), End: start.Add(30 * time.Minute).Format(time.RFC3339)}}
}

func TestPersonalActionsDocumentAndCalendar(t *testing.T) {
	f := newPersonalFixture(t)
	const doc = "work/atlas.md"
	p := f.plan(documentStep("file.create", doc, "# Atlas\n\nReview frosted quartz deployment.\n"), eventStep())
	view := f.load(p, "awaiting_approval", "approval", "approval")
	f.user.call("POST", "runs/"+view.Steps[0].ID+"/approve", map[string]string{"hash": "incorrect"}, 404, nil)
	f.user.call("POST", "workflows/"+p.ID+"/approve", map[string]any{"hash": "incorrect", "version": 1}, 409, nil)
	if _, err := os.Stat(filepath.Join(f.root, doc)); !errors.Is(err, os.ErrNotExist) || f.writes != 0 {
		t.Fatal("effect before approval")
	}
	f.decide(p, "approve", 200)
	f.work()
	f.load(p, "running", "verified", "queued")
	f.work()
	view = f.load(p, "completed", "verified", "verified")
	if f.writes != 1 || f.reads != 1 {
		t.Fatalf("Calendar writes=%d read-backs=%d", f.writes, f.reads)
	}
	if view.Steps[0].Outcome["contentHash"] != digest([]byte("# Atlas\n\nReview frosted quartz deployment.\n")) {
		t.Fatal("invalid file read-back digest")
	}
	f.work()
	view = f.load(p, "completed", "verified", "verified")
	if view.Steps[0].Outcome["synchronized"] != true {
		t.Fatalf("file was verified but indexing was not confirmed: %+v", view.Steps[0].Outcome)
	}
	var search struct{ Results []struct{ Title string } }
	f.user.call("POST", "memory/search", map[string]any{"question": "frosted quartz deployment", "provider": "files", "cloudConsent": false}, 200, &search)
	if !slices.ContainsFunc(search.Results, func(s struct{ Title string }) bool { return s.Title == doc }) {
		t.Fatalf("file missing in search: %+v", search)
	}
	f.user.call("GET", "workflows/focus", nil, 200, nil)
	t.Logf("planning_ms=%d file_execution_ms=%d calendar_execution_ms=%d model_calls=%d model_tokens=%d calendar_writes=%d", view.Planning,
		view.Steps[0].Finished.Sub(view.Steps[0].Started).Milliseconds(), view.Steps[1].Finished.Sub(view.Steps[1].Started).Milliseconds(), view.Calls, *view.Tokens, f.writes)
}

func TestPersonalActionsFileVersionsAndPermissions(t *testing.T) {
	t.Run("edit restore and reject stale rollback", func(t *testing.T) {
		f := newPersonalFixture(t)
		name := "work/current.md"
		file := filepath.Join(f.root, name)
		f.check(os.WriteFile(file, []byte("original"), 0600))
		p := f.plan(documentStep("file.edit", name, "edited"))
		f.decide(p, "approve", 200)
		f.work()
		view := f.load(p, "completed", "verified")
		r := f.request(workflowInput{Restore: view.Steps[0].ID})
		f.decide(r, "approve", 200)
		f.work()
		f.load(r, "completed", "verified")
		data, err := os.ReadFile(file)
		f.check(err)
		if string(data) != "original" {
			t.Fatalf("restore wrote %q", data)
		}
		f.check(os.WriteFile(file, []byte("unrelated user edit"), 0600))
		f.user.call("POST", "workflows", workflowInput{Restore: view.Steps[0].ID}, 409, nil)
	})
	t.Run("stale approval and revocation", func(t *testing.T) {
		f := newPersonalFixture(t)
		name := "work/stale.txt"
		file := filepath.Join(f.root, name)
		f.check(os.WriteFile(file, []byte("base"), 0600))
		p := f.plan(documentStep("file.replace", name, "approved"))
		f.check(os.WriteFile(file, []byte("external version"), 0600))
		f.decide(p, "approve", 409)
		p = f.plan(documentStep("file.replace", name, "approved"))
		f.decide(p, "approve", 200)
		f.check(os.WriteFile(file, []byte("external version after approval"), 0600))
		f.work()
		f.load(p, "failed", "failed")
		data, err := os.ReadFile(file)
		f.check(err)
		if string(data) != "external version after approval" {
			t.Fatal("stale approval overwrote user data")
		}
		p = f.plan(documentStep("file.create", "work/revoked.txt", "no effect"))
		f.decide(p, "approve", 200)
		f.grant(nil)
		f.work()
		f.load(p, "failed", "failed")
		if _, err := os.Stat(filepath.Join(f.root, "work/revoked.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("revoked write ran")
		}
	})
	t.Run("outside root symlinks and collisions", func(t *testing.T) {
		f := newPersonalFixture(t)
		outside := t.TempDir()
		f.check(os.Symlink(outside, filepath.Join(f.root, "work/shortcut")))
		for _, name := range []string{"../outside.txt", "/tmp/outside.txt", "private/denied.txt", "work/shortcut/denied.txt"} {
			f.user.call("POST", "workflows", workflowInput{Goal: "Reject unsafe write", Steps: []workflowStepInput{documentStep("file.create", name, "no effect")}}, 409, nil)
		}
		p := f.plan(documentStep("file.create", "work/occupied.txt", "planned"))
		occupied := filepath.Join(f.root, "work/occupied.txt")
		f.decide(p, "approve", 200)
		f.check(os.WriteFile(occupied, []byte("existing"), 0600))
		f.work()
		f.load(p, "failed", "failed")
		data, err := os.ReadFile(occupied)
		f.check(err)
		if string(data) != "existing" {
			t.Fatal("new file overwrote an existing file")
		}
		entries, err := os.ReadDir(outside)
		f.check(err)
		if len(entries) != 0 {
			t.Fatalf("wrote outside approved root: %v", entries)
		}
		f.user.call("GET", "connections/files/document?path=work/shortcut/denied.txt", nil, 409, nil)
	})
	t.Run("mkdir rename and move", func(t *testing.T) {
		f := newPersonalFixture(t)
		create := f.plan(documentStep("file.mkdir", "work/notes", ""))
		f.decide(create, "approve", 200)
		f.work()
		f.load(create, "completed", "verified")
		f.check(os.WriteFile(filepath.Join(f.root, "work/notes/old.json"), []byte(`{"item":42}`), 0600))
		rename := documentStep("file.rename", "work/notes/old.json", "")
		rename.Payload.File.Destination = "work/notes/current.json"
		p := f.plan(rename)
		f.decide(p, "approve", 200)
		f.work()
		f.load(p, "completed", "verified")
		move := documentStep("file.move", "work/notes/current.json", "")
		move.Payload.File.Destination = "archive/current.json"
		p = f.plan(move)
		f.decide(p, "approve", 200)
		f.work()
		f.load(p, "completed", "verified")
		var read struct{ Body string }
		f.user.call("GET", "connections/files/document?path=archive/current.json", nil, 200, &read)
		if read.Body != `{"item":42}` {
			t.Fatalf("wrong moved document: %q", read.Body)
		}
		f.user.call("GET", "connections/files/document?path=work/notes/current.json", nil, 409, nil)
	})
}

func readFixtureMail(wire string) (map[string]string, error) {
	msg, err := mail.ReadMessage(strings.NewReader(wire))
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil, err
	}
	decoded, err := base64.StdEncoding.DecodeString(string(body))
	return map[string]string{"Message-Id": msg.Header.Get("Message-ID"), "In-Reply-To": msg.Header.Get("In-Reply-To"), "To": msg.Header.Get("To"), "Subject": msg.Header.Get("Subject"), "Body": string(decoded)}, err
}

func TestPersonalActionsRecovery(t *testing.T) {
	t.Run("restart and read back uncertain response", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.dropWrite, f.hideEvent = true, true
		p := f.plan(documentStep("file.create", "work/restart.md", "Completed first"), eventStep())
		f.decide(p, "approve", 200)
		f.work()
		f.load(p, "running", "verified", "queued")
		f.work()
		persisted := f.load(p, "running", "verified", "executing")
		ref := persisted.Steps[1].ID
		if f.writes != 1 {
			t.Fatalf("provider writes at interruption: %d", f.writes)
		}

		f.a = fixtureApp(t)
		f.a.client.Transport = transport(f.provider)
		for i := 0; i < 3; i++ {
			_, err := f.a.db.Exec(t.Context(), `UPDATE jobs SET available_at=now(),lease_until=now()-interval '1 second' WHERE target=$1 AND active`, ref)
			f.check(err)
			f.work()
		}
		f.load(p, "waiting", "verified", "uncertain")
		f.decide(p, "retry", 409)
		f.hideEvent = false
		f.decide(p, "reconcile", 200)
		f.work()
		f.load(p, "completed", "verified", "verified")
		if f.writes != 1 || f.reads != 5 {
			t.Fatalf("expected one create and five read-backs, got %d and %d", f.writes, f.reads)
		}
	})
	t.Run("retry failed calendar without duplicating the document", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.failWrite = true
		name := filepath.Join(f.root, "work/retry.md")
		p := f.plan(documentStep("file.create", "work/retry.md", "Keep this document"), eventStep())
		f.decide(p, "approve", 200)
		f.work()
		prior, err := os.Stat(name)
		f.check(err)
		f.work()
		f.load(p, "partially_completed", "verified", "failed")
		f.failWrite = false
		f.decide(p, "retry", 200)
		f.work()
		f.load(p, "completed", "verified", "verified")
		after, err := os.Stat(name)
		f.check(err)
		if !os.SameFile(prior, after) || f.writes != 1 {
			t.Fatal("confirmed side effect was repeated")
		}
	})
	t.Run("cancel after the first step", func(t *testing.T) {
		f := newPersonalFixture(t)
		p := f.plan(documentStep("file.create", "work/cancel.md", "Keep this document"), eventStep(), documentStep("file.create", "work/skipped.md", "Do not write"))
		f.decide(p, "approve", 200)
		f.work()
		f.load(p, "running", "verified", "queued", "approval")
		f.decide(p, "cancel", 200)
		f.work()
		f.load(p, "cancelled", "verified", "cancelled", "cancelled")
		if f.writes != 0 {
			t.Fatal("cancelled calendar write was dispatched")
		}
		if _, err := os.Stat(filepath.Join(f.root, "work/skipped.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cancelled file step ran")
		}
	})
	t.Run("cancel remaining steps while a provider outcome is unknown", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.dropWrite, f.hideEvent = true, true
		p := f.plan(documentStep("file.create", "work/keep.md", "Verified first"), eventStep(), documentStep("file.create", "work/skip.md", "Do not write"))
		f.decide(p, "approve", 200)
		f.work()
		f.work()
		view := f.load(p, "running", "verified", "executing", "approval")
		f.decide(p, "cancel", 200)
		f.load(p, "cancelling", "verified", "executing", "cancelled")

		f.a = fixtureApp(t)
		f.a.client.Transport = transport(f.provider)
		for i := 0; i < 3; i++ {
			_, err := f.a.db.Exec(t.Context(), `UPDATE jobs SET available_at=now(),lease_until=now()-interval '1 second' WHERE target=$1 AND active`, view.Steps[1].ID)
			f.check(err)
			f.work()
		}
		f.load(p, "waiting", "verified", "uncertain", "cancelled")
		_, status, err := f.a.homeProposal(t.Context(), f.user.owner, p.ID)
		f.check(err)
		var homeStatus struct{ State string }
		f.check(json.Unmarshal(status, &homeStatus))
		if homeStatus.State != "waiting" {
			t.Fatalf("Home saw %q while the cancelled workflow still had an uncertain outcome", homeStatus.State)
		}
		f.decide(p, "retry", 409)
		stale := p
		stale.Version++
		f.decide(stale, "reconcile", 409)

		setCalendarAccess := func(account, scope, calendar string) {
			_, err := f.a.db.Exec(t.Context(), `UPDATE connections SET account=$2,scopes=$3,
 config=jsonb_set(config,'{selected}',jsonb_build_array($4::text)) WHERE owner=$1 AND provider='calendar'`,
				f.user.owner, account, scope, calendar)
			f.check(err)
		}
		for _, access := range []struct{ name, account, scope, calendar string }{
			{"replacement account", "other@example.test", calendarWrite, "primary"},
			{"revoked scope", "owner@example.test", "", "primary"},
			{"deselected calendar", "owner@example.test", calendarWrite, "other"},
		} {
			setCalendarAccess(access.account, access.scope, access.calendar)
			f.decide(p, "reconcile", 409)
			view = f.load(p, "waiting", "verified", "uncertain", "cancelled")
			if view.Steps[1].RecoveryChecks != 0 {
				t.Fatalf("%s consumed a recovery attempt", access.name)
			}
		}
		setCalendarAccess("owner@example.test", calendarWrite, "primary")
		f.hideEvent = false
		f.decide(p, "reconcile", 200)
		f.decide(p, "reconcile", 409)
		setCalendarAccess("owner@example.test", "", "primary")
		f.work()
		f.load(p, "waiting", "verified", "uncertain", "cancelled")
		if f.writes != 1 || f.reads != 4 {
			t.Fatalf("worker contacted the provider after Calendar scope was revoked: %d writes, %d reads", f.writes, f.reads)
		}
		setCalendarAccess("owner@example.test", calendarWrite, "primary")
		f.decide(p, "reconcile", 200)
		f.work()
		f.load(p, "cancelled", "verified", "verified", "cancelled")
		if f.writes != 1 || f.reads != 5 {
			t.Fatalf("expected one create and five read-backs, got %d and %d", f.writes, f.reads)
		}
		if _, err := os.Stat(filepath.Join(f.root, "work/skip.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cancelled downstream file step should not run: %v", err)
		}
	})
	t.Run("approved payload tampering", func(t *testing.T) {
		f := newPersonalFixture(t)
		p := f.plan(documentStep("file.create", "work/tamper.md", "Approved original"))
		view := f.load(p, "awaiting_approval", "approval")
		f.decide(p, "approve", 200)
		_, err := f.a.db.Exec(t.Context(), `UPDATE runs SET payload=jsonb_set(payload,'{body}','"Changed by fixture"') WHERE id=$1`, view.Steps[0].ID)
		f.check(err)
		f.work()
		f.load(p, "failed", "failed")
		if _, err := os.Stat(filepath.Join(f.root, "work/tamper.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("mutated approved payload ran")
		}
	})
}

func TestPersonalActionsEvidenceAndOpenLoops(t *testing.T) {
	f := newPersonalFixture(t)
	t.Run("draft using GitHub context", func(t *testing.T) {
		conn := f.connection("github", "", []string{"org/repo"})
		var src string
		err := f.a.db.QueryRow(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'org/repo#42','issue','Atlas rollout','Frosted quartz deployment is ready.','https://github.com/org/repo/issues/42',now(),'{"Repository":"org/repo","Number":"42"}','fixture-hash') RETURNING id`, f.user.owner, conn).Scan(&src)
		f.check(err)
		p := f.request(workflowInput{Goal: "Draft a status follow-up", Source: src, Steps: []workflowStepInput{{Tool: "email.draft", Payload: action{To: "recipient@example.test"}}}})
		view := f.load(p, "awaiting_approval", "approval")
		if view.Evidence["project"] != "org/repo" || !strings.Contains(view.Steps[0].Payload.Body, "https://github.com/org/repo/issues/42") {
			t.Fatal("approved Gmail draft lacks GitHub context")
		}
		f.decide(p, "approve", 200)
		f.work()
		f.load(p, "completed", "verified")
		if f.drafts != 1 {
			t.Fatalf("Gmail writes=%d", f.drafts)
		}
	})
	t.Run("confirmed open loop and review status", func(t *testing.T) {
		var task, connection, sourceID string
		f.check(f.a.db.QueryRow(t.Context(), `SELECT id FROM connections WHERE owner=$1 AND provider='gmail'`, f.user.owner).Scan(&connection))
		f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'mail-1','mail','Atlas handoff','Could you share the proposal?','https://mail.google.com/',now(),
 '{"From":"recipient@example.test","Thread":"mail-thread","MessageID":"<fixture@example.test>"}','mail-hash') RETURNING id`, f.user.owner, connection).Scan(&sourceID))
		f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO tasks(owner,title,status,origin,kind,project,priority)
 VALUES($1,'Share the Atlas proposal','suggested','gmail','communication','Atlas',1) RETURNING id`, f.user.owner).Scan(&task))
		_, err := f.a.db.Exec(t.Context(), `INSERT INTO task_evidence(owner,task,source) VALUES($1,$2,$3)`, f.user.owner, task, sourceID)
		f.check(err)
		f.user.call("POST", "workflows", workflowInput{Task: task}, 409, nil)
		f.user.call("PATCH", "tasks/"+task, map[string]string{"status": "open"}, 200, nil)
		p := f.request(workflowInput{Task: task})
		view := f.load(p, "awaiting_approval", "approval")
		if view.Evidence["taskTitle"] != "Share the Atlas proposal" || view.Steps[0].Payload.Thread != "mail-thread" {
			t.Fatal("workflow did not bind task evidence")
		}
		f.decide(p, "approve", 200)
		f.work()
		f.load(p, "completed", "verified")
		var out struct {
			Status    string
			Workflows []struct{ ID string }
		}
		f.user.call("GET", "tasks/"+task, nil, 200, &out)
		if out.Status != "awaiting_review" || len(out.Workflows) != 1 || out.Workflows[0].ID != p.ID || f.drafts != 2 {
			t.Fatalf("a draft requires human review and a linked receipt: %+v drafts=%d", out, f.drafts)
		}
	})
}

func TestPersonalActionsRevisionRequiresNewApproval(t *testing.T) {
	f := newPersonalFixture(t)
	p := f.plan(documentStep("file.create", "work/revision.md", "Old contents"))
	q := f.request(workflowInput{Goal: "Write revised contents", Replaces: p.ID, Steps: []workflowStepInput{
		documentStep("file.create", "work/revision.md", "Revised contents"),
	}})
	if p.Version != 1 || q.Version != 2 || p.Hash == q.Hash {
		t.Fatal("Revision did not seal a new version")
	}
	f.load(p, "cancelled", "cancelled")
	f.decide(p, "approve", 409)
	f.user.call("POST", "workflows/"+q.ID+"/approve", map[string]any{"hash": p.Hash, "version": p.Version}, 409, nil)
	f.decide(q, "approve", 200)
	f.work()
	f.load(q, "completed", "verified")
	data, err := os.ReadFile(filepath.Join(f.root, "work/revision.md"))
	f.check(err)
	if string(data) != "Revised contents" {
		t.Fatalf("revised proposal produced %q", data)
	}
}

func TestPersonalActionsRecoveryAfterFileMutation(t *testing.T) {
	f := newPersonalFixture(t)
	p := f.plan(documentStep("file.create", "work/restarted.md", "Durable file effect"))
	view := f.load(p, "awaiting_approval", "approval")
	step := view.Steps[0]
	f.decide(p, "approve", 200)
	r := runRecord{ID: step.ID, Tool: step.Tool, Payload: step.Payload, Workflow: p.ID}
	ex, err := openFileExecution(r)
	f.check(err)
	defer ex.close()
	r.Ref, err = ex.stageFile(r)
	f.check(err)
	_, err = f.a.db.Exec(t.Context(), `UPDATE runs SET state='executing',provider_ref=$2,started_at=now() WHERE id=$1`, r.ID, r.Ref)
	f.check(err)
	if _, state := ex.apply(r, true); state != "verified" {
		t.Fatalf("expected file OS mutation before simulated crash, got %s", state)
	}
	prior, err := os.Stat(filepath.Join(f.root, "work/restarted.md"))
	f.check(err)
	f.a = fixtureApp(t)
	f.a.client.Transport = transport(f.provider)
	f.work()
	f.load(p, "completed", "verified")
	after, err := os.Stat(filepath.Join(f.root, "work/restarted.md"))
	f.check(err)
	if !os.SameFile(prior, after) {
		t.Fatal("recovery recreated the document")
	}
}

func TestPersonalActionsRollBackOnlyVerifiedDisplacedFile(t *testing.T) {
	for _, kind := range []string{"text", "oversized", "directory", "unrelated-file", "legacy"} {
		t.Run(kind, func(t *testing.T) {
			unverifiable := kind == "directory" || kind == "unrelated-file"
			f := newPersonalFixture(t)
			folder := filepath.Join(f.root, "work")
			target := filepath.Join(folder, "rollback.md")
			f.check(os.WriteFile(target, []byte("reviewed original"), 0600))
			p := f.plan(documentStep("file.edit", "work/rollback.md", "approved replacement"))
			step := f.load(p, "awaiting_approval", "approval").Steps[0]
			r := runRecord{ID: step.ID, Tool: step.Tool, Payload: step.Payload, Workflow: p.ID}
			ex, err := openFileExecution(r)
			f.check(err)
			defer ex.close()
			r.Ref, err = ex.stageFile(r)
			f.check(err)
			if kind == "legacy" {
				r.Ref, _, _ = strings.Cut(r.Ref, "/")
				_, state := ex.apply(r, true)
				data, err := os.ReadFile(target)
				f.check(err)
				if state != "failed" || string(data) != "reviewed original" {
					t.Fatalf("an old staged edit could exchange without binding the original: %s", state)
				}
				return
			}
			hostEdit := "host edit after review"
			if kind == "oversized" {
				hostEdit = strings.Repeat("x", fileActionLimit+1)
			}
			f.check(os.WriteFile(target, []byte(hostEdit), 0600))
			pending := filepath.Join(folder, ex.stage)
			displaced := filepath.Join(folder, "displaced.md")
			f.check(os.Rename(target, displaced))
			f.check(os.Rename(pending, target))
			if kind == "directory" {
				f.check(os.Mkdir(pending, 0700))
			} else if kind == "unrelated-file" {
				f.check(os.WriteFile(pending, []byte("unrelated file"), 0600))
			} else {
				f.check(os.Rename(displaced, pending))
			}
			_, state := ex.apply(r, false)
			data, err := os.ReadFile(target)
			f.check(err)
			if unverifiable && (state != "uncertain" || string(data) != "approved replacement") ||
				!unverifiable && (state != "failed" || string(data) != hostEdit) {
				t.Fatalf("unexpected cancelled replacement recovery: state=%s contents=%q", state, data)
			}
		})
	}
}

func TestPersonalActionsLocalPlannerContract(t *testing.T) {
	f := newPersonalFixture(t)
	ctx := t.Context()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	settings := map[string]string{"inference": "ollama", "model": "synth-fixture"}
	raw, _ := json.Marshal(settings)
	_, err := f.a.db.Exec(ctx, "UPDATE users SET settings=$2 WHERE id=$1", f.user.owner, raw)
	f.check(err)
	reject := false
	var inference int
	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "localhost:11434" {
			t.Fatal("planning attempted a nonlocal request")
		}
		switch req.URL.Path {
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			inference++
			tool := "file.create"
			if reject {
				tool = "email.send"
			}
			response, _ := json.Marshal(map[string]any{"message": map[string]string{"content": fmt.Sprintf(`{"steps":[{"action":%q,"payload":{"file":{"path":"work/planned.md"},"body":"Local planner fixture"}}]}`, tool)}, "prompt_eval_count": 84, "eval_count": 32})
			return respond(200, string(response)), nil
		default:
			t.Fatal("unexpected local model request")
			return nil, nil
		}
	})
	p := f.request(workflowInput{Goal: "Create a Markdown note with my review summary"})
	view := f.load(p, "awaiting_approval", "approval")
	if view.Calls != 1 || view.Tokens == nil || *view.Tokens != 116 || inference != 1 {
		t.Fatalf("missing model measurement: %+v", view)
	}
	if _, err = os.Stat(filepath.Join(f.root, "work/planned.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("model proposal wrote a file")
	}
	f.decide(p, "approve", 200)
	f.work()
	f.load(p, "completed", "verified")
	reject = true
	f.user.call("POST", "workflows", workflowInput{Goal: "Try an unsupported model action"}, 400, nil)
	t.Logf("fake-model plan planning_ms=%d inference_calls=%d inference_tokens=%d rejected_model_proposals=%d", view.Planning, view.Calls, *view.Tokens, inference-view.Calls)
}

func TestPersonalActionsVerifiedSchedulingCompletesOpenLoop(t *testing.T) {
	f := newPersonalFixture(t)
	var task string
	f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO tasks(owner,title,status,kind) VALUES($1,'Review Atlas','open','scheduling') RETURNING id`, f.user.owner).Scan(&task))
	p := f.request(workflowInput{Task: task})
	f.decide(p, "approve", 200)
	f.work()
	f.load(p, "completed", "verified")
	var out struct{ Status string }
	f.user.call("GET", "tasks/"+task, nil, 200, &out)
	if out.Status != "completed" || f.writes != 1 {
		t.Fatalf("verified scheduling did not complete the task: %+v writes=%d", out, f.writes)
	}
}

func TestPersonalActionsGitHubIssueVerification(t *testing.T) {
	f := newPersonalFixture(t)
	f.connection("github", "", []string{"org/repo"})
	var title, body string
	writes, readbacks := 0, 0
	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(req, "org/repo", 1202); res != nil {
			return res, nil
		}
		if req.URL.Host != "api.github.com" {
			return nil, errors.New("unexpected fixture provider")
		}
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/repositories/1202/issues":
			writes++
			var p struct{ Title, Body string }
			f.check(json.NewDecoder(req.Body).Decode(&p))
			title, body = p.Title, p.Body
			return respond(201, `{"id":128,"number":73}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/repositories/1202/issues/73":
			readbacks++
			raw, _ := json.Marshal(map[string]any{"id": 128, "number": 73, "title": title, "body": body, "html_url": "https://github.com/org/repo/issues/73"})
			return respond(200, string(raw)), nil
		}
		return nil, errors.New("unexpected fixture GitHub request")
	})
	p := f.plan(documentStep("file.create", "work/issue-review.md", "Review notes"),
		workflowStepInput{Tool: "github.issue", Payload: action{Repository: "org/repo", Title: "Review Atlas deployment", Body: "Confirm the change window"}})
	f.decide(p, "approve", 200)
	f.work()
	if writes != 0 {
		t.Fatal("GitHub step executed before file verification")
	}
	f.work()
	view := f.load(p, "completed", "verified", "verified")
	if writes != 1 || readbacks != 1 || view.Steps[1].Outcome["url"] != "https://github.com/org/repo/issues/73" {
		t.Fatalf("wrong GitHub receipt: %+v, writes=%d reads=%d", view.Steps[1].Outcome, writes, readbacks)
	}
}

func TestPersonalActionsWithLocalOllama(t *testing.T) {
	model := os.Getenv("EVAL_OLLAMA_CHAT_MODEL")
	if model == "" {
		t.Skip("EVAL_OLLAMA_CHAT_MODEL is unset")
	}
	f := newPersonalFixture(t)
	var response string
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("Synthetic planner response: %s", response)
		}
	})
	f.a.client = &http.Client{Timeout: 20 * time.Second, Transport: transport(func(req *http.Request) (*http.Response, error) {
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil || req.URL.Path != "/api/chat" {
			return res, err
		}
		defer res.Body.Close()
		raw, err := readBounded(res.Body, 1<<16)
		if err != nil {
			return nil, err
		}
		response = string(raw)
		res.Body = io.NopCloser(bytes.NewReader(raw))
		return res, nil
	})}
	cfg, _ := json.Marshal(settings{Inference: "ollama", Model: model, Timezone: "UTC"})
	_, err := f.a.db.Exec(t.Context(), "UPDATE users SET settings=$2 WHERE id=$1", f.user.owner, cfg)
	f.check(err)
	p := f.request(workflowInput{Goal: "Create the Markdown document work/synthetic-planner.md with this exact text: Phase four synthetic planning check."})
	view := f.load(p, "awaiting_approval", "approval")
	if view.Steps[0].Tool != "file.create" || view.Steps[0].Payload.File == nil || view.Steps[0].Payload.File.Path != "work/synthetic-planner.md" ||
		view.Steps[0].Payload.Body != "Phase four synthetic planning check." || view.Calls != 1 || view.Tokens == nil {
		t.Fatalf("unexpected local model plan: %+v", view)
	}
	f.decide(p, "approve", 200)
	f.work()
	f.load(p, "completed", "verified")
	t.Logf("local_model=%s planning_ms=%d inference_calls=%d inference_tokens=%d", model, view.Planning, view.Calls, *view.Tokens)
}

func TestApprovalPolicyExecution(t *testing.T) {
	f := newPersonalFixture(t)
	ctx := t.Context()

	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "yolo"}, 400, nil)
	var updated settings
	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "local"}, 200, &updated)
	if updated.ApprovalPolicy != "local" {
		t.Fatalf("expected approvalPolicy=local, got %+v", updated)
	}

	var localRes struct {
		ID           string
		State        string
		AutoApproved bool
	}
	f.user.call("POST", "workflows", workflowInput{
		Goal:  "Create local note automatically",
		Steps: []workflowStepInput{documentStep("file.create", "work/auto-local.md", "Local policy draft")},
	}, 201, &localRes)
	if !localRes.AutoApproved || localRes.State != "running" {
		t.Fatalf("expected local workflow to auto-approve, got %+v", localRes)
	}
	f.work()
	f.load(fixtureWorkflow{ID: localRes.ID}, "completed", "verified")

	var mixedRes struct {
		ID           string
		State        string
		AutoApproved bool
	}
	f.user.call("POST", "workflows", workflowInput{
		Goal:  "Mixed local and external steps",
		Steps: []workflowStepInput{documentStep("file.create", "work/mixed.md", "Needs review"), eventStep()},
	}, 201, &mixedRes)
	if mixedRes.AutoApproved || mixedRes.State != "awaiting_approval" {
		t.Fatalf("expected mixed workflow under local policy to wait for approval, got %+v", mixedRes)
	}

	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, &updated)
	if updated.ApprovalPolicy != "full" {
		t.Fatalf("expected approvalPolicy=full, got %+v", updated)
	}
	var fullRes struct {
		ID           string
		State        string
		AutoApproved bool
	}
	f.user.call("POST", "workflows", workflowInput{
		Goal:  "Create doc and calendar block automatically",
		Steps: []workflowStepInput{documentStep("file.create", "work/auto-full.md", "Full policy write"), eventStep()},
	}, 201, &fullRes)
	if !fullRes.AutoApproved || fullRes.State != "running" {
		t.Fatalf("expected full workflow to auto-approve, got %+v", fullRes)
	}
	f.work()
	f.work()
	f.load(fixtureWorkflow{ID: fullRes.ID}, "completed", "verified", "verified")

	var calConn string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calConn))
	_, err := f.a.db.Exec(ctx, `UPDATE connections SET config='{"selected":["team@example.test","primary"]}' WHERE id=$1`, calConn)
	f.check(err)
	var preview struct {
		Payload action
	}
	f.user.call("POST", "runs", map[string]any{"tool": "calendar.create", "preview": true, "payload": map[string]string{"title": "Primary check"}}, 200, &preview)
	if preview.Payload.Calendar != "primary" {
		t.Fatalf("expected default calendar to prefer primary, got %q", preview.Payload.Calendar)
	}

	var runRes struct {
		ID           string
		State        string
		AutoApproved bool
	}
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.create",
		"payload": action{Title: "Review Atlas", Start: "2030-04-02T15:00:00Z", End: "2030-04-02T15:30:00Z", Timezone: "UTC", Calendar: "primary"},
	}, 201, &runRes)
	if !runRes.AutoApproved || runRes.State != "queued" {
		t.Fatalf("expected standalone external run to auto-approve in full mode, got %+v", runRes)
	}
	f.work()

	// Replay the upgrade against the real queue events while preserving the test database.
	tx, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data,created_at)
 VALUES($1,$2,'queued','{"autoApproved":"full"}',now()-interval '25 hours')`, f.user.owner, runRes.ID)
	f.check(err)
	_, err = tx.Exec(ctx, `DROP TABLE automatic_external_reservations`)
	f.check(err)
	upgrade, err := migrations.ReadFile("migrations/027.sql")
	f.check(err)
	_, err = tx.Exec(ctx, string(upgrade))
	f.check(err)
	var carried int
	f.check(tx.QueryRow(ctx, `SELECT coalesce(sum(actions),0) FROM automatic_external_reservations WHERE owner=$1`, f.user.owner).Scan(&carried))
	if carried != 2 {
		t.Fatalf("migration should carry the two recent external slots, got %d", carried)
	}
	f.check(tx.Rollback(ctx))

	_, err = f.a.db.Exec(ctx, `INSERT INTO automatic_external_reservations(owner,actions) VALUES($1,$2)`, f.user.owner, autoExternalDailyLimit-2)
	f.check(err)
	// Simulate source or history cleanup removing the previously approved work.
	_, err = f.a.db.Exec(ctx, `DELETE FROM runs WHERE owner=$1 AND id=$2`, f.user.owner, runRes.ID)
	f.check(err)
	_, err = f.a.db.Exec(ctx, `DELETE FROM workflows WHERE owner=$1 AND id=$2`, f.user.owner, fullRes.ID)
	f.check(err)
	request := map[string]any{
		"tool":    "calendar.create",
		"payload": action{Title: "Capped calendar", Start: "2030-04-03T15:00:00Z", End: "2030-04-03T15:30:00Z", Timezone: "UTC", Calendar: "primary"},
	}
	var cappedRes struct {
		ID           string
		State        string
		AutoApproved bool
	}
	f.user.call("POST", "runs", request, 201, &cappedRes)
	if cappedRes.AutoApproved || cappedRes.State != "approval" {
		t.Fatalf("deleting action history reopened the external cap: %+v", cappedRes)
	}
	_, err = f.a.db.Exec(ctx, `UPDATE automatic_external_reservations SET reserved_at=now()-interval '25 hours' WHERE owner=$1`, f.user.owner)
	f.check(err)
	f.user.call("POST", "runs", request, 201, &cappedRes)
	if !cappedRes.AutoApproved || cappedRes.State != "queued" {
		t.Fatalf("expired reservations still blocked auto-approval: %+v", cappedRes)
	}
	f.check(f.a.enforceRetention(ctx, job{owner: f.user.owner}))
	var count int
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM automatic_external_reservations WHERE owner=$1`, f.user.owner).Scan(&count))
	if count != 1 {
		t.Fatalf("retention should keep just the active reservation, got %d", count)
	}
}

func TestApprovalPolicyCountsWorkflowActionsAndRechecksQueue(t *testing.T) {
	f := newPersonalFixture(t)
	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, nil)
	first, second := eventStep(), eventStep()
	second.Payload.Title = "Second appointment"
	second.Payload.Start = "2030-04-01T16:00:00Z"
	second.Payload.End = "2030-04-01T16:30:00Z"
	var plan fixtureWorkflow
	f.user.call("POST", "workflows", workflowInput{Goal: "Two separate appointments", Steps: []workflowStepInput{first, second}}, 201, &plan)
	f.load(plan, "running", "queued", "approval")
	_, err := f.a.db.Exec(t.Context(), `INSERT INTO automatic_external_reservations(owner,actions) VALUES($1,$2)`, f.user.owner, autoExternalDailyLimit-3)
	f.check(err)
	var blocked fixtureWorkflow
	f.user.call("POST", "workflows", workflowInput{Goal: "Both appointments require review", Steps: []workflowStepInput{first, second}}, 201, &blocked)
	f.load(blocked, "awaiting_approval", "approval", "approval")

	responses := make(chan *httptest.ResponseRecorder, 2)
	for _, step := range []workflowStepInput{first, second} {
		body, err := json.Marshal(workflowInput{Goal: step.Payload.Title, Steps: []workflowStepInput{step}})
		f.check(err)
		go func() {
			req := httptest.NewRequest(http.MethodPost, "http://localhost:3000/api/workflows", bytes.NewReader(body))
			req.Header.Set("Origin", "http://localhost:3000")
			req.AddCookie(&http.Cookie{Name: "continuum_session", Value: f.user.cookie})
			response := httptest.NewRecorder()
			f.user.handler.ServeHTTP(response, req)
			responses <- response
		}()
	}
	var queued int
	for range 2 {
		response := <-responses
		if response.Code != 201 {
			t.Fatalf("concurrent workflow proposal failed: %d %s", response.Code, response.Body)
		}
		var result fixtureWorkflow
		f.check(json.Unmarshal(response.Body.Bytes(), &result))
		if result.State == "running" {
			queued++
		}
	}
	if queued != 1 {
		t.Fatalf("expected one reservation for the last external slot, got %d", queued)
	}

	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "local"}, 200, nil)
	f.work()
	f.load(plan, "failed", "failed", "approval")
	if f.writes != 0 {
		t.Fatal("a downgrade before execution did not prevent the Calendar write")
	}
}

func TestAutomaticFileDoesNotPublishAfterDowngrade(t *testing.T) {
	f := newPersonalFixture(t)
	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "local"}, 200, nil)
	var plan fixtureWorkflow
	f.user.call("POST", "workflows", workflowInput{Goal: "Check file publication policy", Steps: []workflowStepInput{
		documentStep("file.create", "work/downgraded.md", "This should stay staged"),
	}}, 201, &plan)
	step := f.load(plan, "running", "queued").Steps[0]
	r := runRecord{ID: step.ID, Tool: step.Tool, Payload: step.Payload, Workflow: plan.ID}
	ex, err := openFileExecution(r)
	f.check(err)
	defer ex.close()
	r.Ref, err = ex.stageFile(r)
	f.check(err)
	_, err = f.a.db.Exec(t.Context(), `UPDATE runs SET state='executing',provider_ref=$2,started_at=now() WHERE id=$1`, r.ID, r.Ref)
	f.check(err)
	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "ask"}, 200, nil)
	f.work()
	f.load(plan, "failed", "failed")
	if _, err := os.Stat(filepath.Join(f.root, "work/downgraded.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a staged file was published after approval downgraded: %v", err)
	}
}

func TestAutomaticCalendarWriteRechecksPolicyAfterAvailability(t *testing.T) {
	f := newPersonalFixture(t)
	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, nil)
	var downgrade bool
	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if downgrade && strings.HasSuffix(req.URL.Path, "/freeBusy") {
			downgrade = false
			f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "ask"}, 200, nil)
		}
		return f.provider(req)
	})
	var plan fixtureWorkflow
	f.user.call("POST", "workflows", workflowInput{Goal: "Verify policy at the write boundary", Steps: []workflowStepInput{eventStep()}}, 201, &plan)
	f.load(plan, "running", "queued")
	downgrade = true
	f.work()
	f.load(plan, "failed", "failed")
	if downgrade || f.writes != 0 {
		t.Fatalf("expected no Calendar write after downgrade, got %d", f.writes)
	}
}

func TestCalendarDeleteAbsenceRequiresCalendarAccess(t *testing.T) {
	for _, role := range []string{"owner", "writer", "reader", "missing"} {
		t.Run(role, func(t *testing.T) {
			a := &app{client: &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/events/approved") {
					return respond(404, `{}`), nil
				}
				if req.URL.Query().Get("fields") != "accessRole" {
					t.Fatalf("unexpected Calendar request %s", req.URL)
				}
				if role == "missing" {
					return respond(404, `{}`), nil
				}
				return respond(200, fmt.Sprintf(`{"accessRole":%q}`, role)), nil
			})}}
			_, err := a.reconcile(t.Context(), connection{}, "fixture", runRecord{
				Tool: "calendar.delete", Payload: action{Calendar: "shared", EventID: "approved"},
			})
			if (err == nil) != (role == "owner" || role == "writer") {
				t.Fatalf("unexpected deletion read-back for Calendar access role %s: %v", role, err)
			}
		})
	}
}

func TestCalendarDeleteExecutionAndSafety(t *testing.T) {
	f := newPersonalFixture(t)
	type calItem struct {
		id, cal, summary, start, end, status string
	}
	events := []calItem{
		{id: "evt-1", cal: "primary", summary: "Continuum full policy check", start: "2030-04-05T15:00:00Z", end: "2030-04-05T15:30:00Z", status: "confirmed"},
		{id: "evt-dup", cal: "primary", summary: "Ambiguous check", start: "2030-04-06T15:00:00Z", end: "2030-04-06T15:30:00Z", status: "confirmed"},
		{id: "evt-dup-2", cal: "primary", summary: "Ambiguous check", start: "2030-04-07T15:00:00Z", end: "2030-04-07T15:30:00Z", status: "confirmed"},
		{id: "evt-full", cal: "primary", summary: "Full mode delete check", start: "2030-04-08T15:00:00Z", end: "2030-04-08T15:30:00Z", status: "confirmed"},
	}
	deletes := 0
	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "www.googleapis.com" || req.URL.Host == "calendar.googleapis.com" {
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/events") {
				if req.URL.Query().Get("fields") == "accessRole" {
					return respond(200, `{"accessRole":"owner"}`), nil
				}
				q := strings.ToLower(req.URL.Query().Get("q"))
				var items []map[string]any
				for _, ev := range events {
					if q == "" || strings.Contains(strings.ToLower(ev.summary), q) {
						items = append(items, map[string]any{
							"id": ev.id, "status": ev.status, "summary": ev.summary,
							"start": map[string]string{"dateTime": ev.start, "timeZone": "UTC"},
							"end":   map[string]string{"dateTime": ev.end, "timeZone": "UTC"},
						})
					}
				}
				raw, _ := json.Marshal(map[string]any{"items": items})
				return respond(200, string(raw)), nil
			}
			if strings.Contains(req.URL.Path, "/events/") {
				id := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
				if req.Method == http.MethodDelete {
					deletes++
					for i := range events {
						if events[i].id == id {
							events[i].status = "cancelled"
							return respond(204, ""), nil
						}
					}
					return respond(404, `{}`), nil
				}
				if req.Method == http.MethodGet {
					for _, ev := range events {
						if ev.id == id {
							if ev.id == "evt-full" && ev.status == "cancelled" {
								return respond(410, `{}`), nil
							}
							raw, _ := json.Marshal(map[string]any{
								"id": ev.id, "status": ev.status, "summary": ev.summary,
								"htmlLink": "https://calendar.google.com/event?eid=" + ev.id,
								"start":    map[string]string{"dateTime": ev.start, "timeZone": "UTC"},
								"end":      map[string]string{"dateTime": ev.end, "timeZone": "UTC"},
							})
							return respond(200, string(raw)), nil
						}
					}
					return respond(404, `{}`), nil
				}
			}
		}
		return f.provider(req)
	})

	f.user.call("POST", "workflows", workflowInput{
		Goal:  "Delete missing event",
		Steps: []workflowStepInput{{Tool: "calendar.delete", Payload: action{Title: "Does not exist"}}},
	}, 409, nil)
	f.user.call("POST", "workflows", workflowInput{
		Goal:  "Delete ambiguous event",
		Steps: []workflowStepInput{{Tool: "calendar.delete", Payload: action{Title: "Ambiguous check"}}},
	}, 409, nil)

	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "local"}, 200, nil)
	var gated struct {
		ID           string
		Hash         string
		Version      int
		State        string
		AutoApproved bool
	}
	f.user.call("POST", "workflows", workflowInput{
		Goal:  "Delete Continuum full policy check",
		Steps: []workflowStepInput{{Tool: "calendar.delete", Payload: action{Title: "Continuum full policy check"}}},
	}, 201, &gated)
	if gated.AutoApproved || gated.State != "awaiting_approval" {
		t.Fatalf("expected calendar.delete to wait for approval under local policy, got %+v", gated)
	}
	view := f.load(fixtureWorkflow{ID: gated.ID}, "awaiting_approval", "approval")
	if view.Steps[0].Payload.EventID != "evt-1" || view.Steps[0].Payload.Calendar != "primary" {
		t.Fatalf("expected exact sealed eventId/calendar before approval, got %+v", view.Steps[0].Payload)
	}
	f.decide(fixtureWorkflow{ID: gated.ID, Hash: gated.Hash, Version: gated.Version}, "approve", 200)
	f.work()
	done := f.load(fixtureWorkflow{ID: gated.ID}, "completed", "verified")
	if deletes != 1 || done.Steps[0].Outcome["verification"] == "" {
		t.Fatalf("expected verified calendar deletion, deletes=%d outcome=%+v", deletes, done.Steps[0].Outcome)
	}

	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, nil)
	var autoRun struct {
		ID           string
		State        string
		AutoApproved bool
	}
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.delete",
		"payload": action{Title: "Full mode delete check", Start: "2030-04-08T15:00:00Z"},
	}, 201, &autoRun)
	if !autoRun.AutoApproved || autoRun.State != "queued" {
		t.Fatalf("expected calendar.delete standalone run to auto-approve in full mode, got %+v", autoRun)
	}
	f.work()
	var runView struct {
		State   string
		Outcome map[string]any
	}
	f.user.call("GET", "runs/"+autoRun.ID, nil, 200, &runView)
	if runView.State != "verified" || deletes != 2 {
		t.Fatalf("expected verified standalone calendar.delete run, got %+v deletes=%d", runView, deletes)
	}
	var manualAutoCount, autoPolicyCount int
	f.check(f.a.db.QueryRow(t.Context(), `SELECT count(*) FROM run_events WHERE owner=$1 AND run=$2 AND stage='queued' AND coalesce(data->>'autoApproved','')<>''`, f.user.owner, done.Steps[0].ID).Scan(&manualAutoCount))
	f.check(f.a.db.QueryRow(t.Context(), `SELECT count(*) FROM run_events WHERE owner=$1 AND run=$2 AND stage='queued' AND data->>'actor'='policy' AND data->>'autoApproved'='full'`, f.user.owner, autoRun.ID).Scan(&autoPolicyCount))
	if manualAutoCount != 0 || autoPolicyCount != 1 {
		t.Fatalf("expected receipts to distinguish manual vs automatic approval, manualAuto=%d autoPolicy=%d", manualAutoCount, autoPolicyCount)
	}

	start := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	f.user.call("POST", "workflows", workflowInput{
		Goal: "Reject duplicate calendar steps",
		Steps: []workflowStepInput{
			{Tool: "calendar.create", Payload: action{Title: "Study time", Calendar: "primary", Timezone: "UTC", Start: start.Format(time.RFC3339), End: start.Add(time.Hour).Format(time.RFC3339)}},
			{Tool: "calendar.create", Payload: action{Title: "Study time", Calendar: "primary", Timezone: "UTC", Start: start.Add(time.Hour).Format(time.RFC3339), End: start.Add(2 * time.Hour).Format(time.RFC3339)}},
		},
	}, 409, nil)
	f.user.call("POST", "workflows", workflowInput{
		Goal: "Reject duplicate file steps",
		Steps: []workflowStepInput{
			documentStep("file.create", "work/dup.md", "One"),
			documentStep("file.create", "work/dup.md", "Two"),
		},
	}, 409, nil)
}

func TestCalendarDeleteRejectsRecurringTargets(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()

	deletes := 0
	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "www.googleapis.com" {
			switch req.Method {
			case "DELETE":
				deletes++
				return respond(204, ""), nil
			case "GET":
				switch {
				case strings.HasSuffix(req.URL.Path, "/events/master-series"):
					return respond(200, `{"id":"master-series","status":"confirmed","summary":"Weekly Atlas sync","recurrence":["RRULE:FREQ=WEEKLY"],"start":{"dateTime":"2030-04-08T15:00:00Z"},"end":{"dateTime":"2030-04-08T15:30:00Z"}}`), nil
				case strings.HasSuffix(req.URL.Path, "/events/series-1_20300408"):
					return respond(200, `{"id":"series-1_20300408","status":"confirmed","summary":"Weekly Atlas instance","recurringEventId":"series-1","start":{"dateTime":"2030-04-08T15:00:00Z"},"end":{"dateTime":"2030-04-08T15:30:00Z"}}`), nil
				case strings.HasSuffix(req.URL.Path, "/events"):
					if req.URL.Query().Get("q") == "Weekly Atlas instance" {
						return respond(200, `{"items":[{"id":"series-1_20300408","status":"confirmed","summary":"Weekly Atlas instance","recurringEventId":"series-1","start":{"dateTime":"2030-04-08T15:00:00Z"},"end":{"dateTime":"2030-04-08T15:30:00Z"}}]}`), nil
					}
					return respond(200, `{"items":[]}`), nil
				}
			}
		}
		return f.provider(req)
	})

	for _, tc := range []struct {
		name    string
		payload action
	}{
		{"master series by id", action{EventID: "master-series"}},
		{"recurring instance by id", action{EventID: "series-1_20300408"}},
		{"recurring instance by title", action{Title: "Weekly Atlas instance"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.user.call("POST", "workflows", workflowInput{
				Goal:  "Delete " + tc.name,
				Steps: []workflowStepInput{{Tool: "calendar.delete", Payload: tc.payload}},
			}, 409, nil)
			f.user.call("POST", "runs", map[string]any{
				"tool":    "calendar.delete",
				"payload": tc.payload,
			}, 409, nil)
		})
	}
	if deletes != 0 {
		t.Fatalf("expected zero deletes for recurring targets, got %d", deletes)
	}
}

func TestCalendarUpdateAndGitHubIssueUpdate(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	ctx := t.Context()

	var calConn, ghConn string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calConn))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,credential,account,scopes,config,status)
 VALUES($1,'github',$2,'fixture-gh','repo','{"selected":["org/atlas"]}'::jsonb,'connected') RETURNING id`,
		f.user.owner, f.a.seal([]byte(`{"access":"gh-fixture"}`), f.user.owner+":github")).Scan(&ghConn))

	start := time.Date(2030, 5, 1, 15, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	newStart := start.Add(15 * time.Minute)
	newEnd := newStart.Add(30 * time.Minute)
	conflictSlot := start.Add(2 * time.Hour)
	ongoingStart := time.Now().UTC().Add(-15 * time.Minute).Truncate(time.Second)
	ongoingEnd := ongoingStart.Add(30 * time.Minute)
	innerConflict := false
	lateConflict := false
	patches := 0
	ghPatches := 0

	eventState := map[string]any{
		"id":          "evt-upd-1",
		"status":      "confirmed",
		"summary":     "Review Atlas",
		"description": "Pre-launch check.",
		"htmlLink":    "https://calendar.google.com/event?eid=evt-upd-1",
		"start":       map[string]string{"dateTime": start.Format(time.RFC3339), "timeZone": "UTC"},
		"end":         map[string]string{"dateTime": end.Format(time.RFC3339), "timeZone": "UTC"},
	}
	issueState := "open"
	issueTitle := "Atlas launch checklist"
	issueBody := "We decided to cut v1 on Friday."

	// Seed existing Calendar event so reschedule records prior_schedule and schedule_changed_at.
	tx, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx.Rollback(ctx)
	f.check(ingest(ctx, tx, f.user.owner, calConn, "calendar", "UTC", source{
		ID: "primary:evt-upd-1", Kind: "event", Title: "Review Atlas", Body: "Pre-launch check.",
		URL: "https://calendar.google.com/event?eid=evt-upd-1", At: start,
		Meta: metadata{Calendar: "primary", State: "confirmed", Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)},
	}))
	f.check(ingest(ctx, tx, f.user.owner, ghConn, "github", "UTC", source{
		ID: "org/atlas#12", Kind: "issue", Title: issueTitle, Body: issueBody,
		URL: "https://github.com/org/atlas/issues/12", At: start,
		Meta: metadata{Repository: "org/atlas", Number: "12", State: "open"},
	}))
	f.check(tx.Commit(ctx))

	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(r, "org/atlas", 1201); res != nil {
			return res, nil
		}
		switch {
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/freeBusy"):
			var req struct{ TimeMin, TimeMax string }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			tMin, _ := time.Parse(time.RFC3339, req.TimeMin)
			// Overlap only against our own original [start, end] vs genuine busy slot [conflictSlot, conflictSlot+30m].
			var busy []map[string]string
			if lateConflict || !tMin.Before(conflictSlot.Add(-30*time.Minute)) {
				busy = append(busy, map[string]string{"start": conflictSlot.Format(time.RFC3339), "end": conflictSlot.Add(30 * time.Minute).Format(time.RFC3339)})
				if lateConflict {
					busy = append(busy, map[string]string{"start": tMin.Format(time.RFC3339), "end": tMin.Add(time.Hour).Format(time.RFC3339)})
				}
			} else {
				busy = append(busy, map[string]string{"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339)})
			}
			raw, _ := json.Marshal(map[string]any{"calendars": map[string]any{"owner@example.test": map[string]any{"busy": busy}}})
			return respond(200, string(raw)), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			items := []any{eventState}
			if innerConflict {
				items = append(items, map[string]any{
					"id": "evt-inner", "status": "confirmed", "summary": "Inner Conflict",
					"start": map[string]string{"dateTime": start.Add(10 * time.Minute).Format(time.RFC3339), "timeZone": "UTC"},
					"end":   map[string]string{"dateTime": start.Add(25 * time.Minute).Format(time.RFC3339), "timeZone": "UTC"},
				})
			}
			if lateConflict {
				items = append(items, map[string]any{
					"id": "evt-late", "status": "confirmed", "summary": "Late Conflict",
					"start": map[string]string{"dateTime": start.Add(30 * time.Minute).Format(time.RFC3339), "timeZone": "UTC"},
					"end":   map[string]string{"dateTime": start.Add(45 * time.Minute).Format(time.RFC3339), "timeZone": "UTC"},
				})
			}
			if r.URL.Query().Get("timeMin") == conflictSlot.Format(time.RFC3339) {
				items = append(items, map[string]any{
					"id": "evt-busy", "status": "confirmed", "summary": "Busy Slot",
					"start": map[string]string{"dateTime": conflictSlot.Format(time.RFC3339), "timeZone": "UTC"},
					"end":   map[string]string{"dateTime": conflictSlot.Add(30 * time.Minute).Format(time.RFC3339), "timeZone": "UTC"},
				})
			}
			raw, _ := json.Marshal(map[string]any{"items": items})
			return respond(200, string(raw)), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/events/evt-ongoing"):
			raw, _ := json.Marshal(map[string]any{
				"id": "evt-ongoing", "status": "confirmed", "summary": "Live check-in",
				"start": map[string]string{"dateTime": ongoingStart.Format(time.RFC3339), "timeZone": "UTC"},
				"end":   map[string]string{"dateTime": ongoingEnd.Format(time.RFC3339), "timeZone": "UTC"},
			})
			return respond(200, string(raw)), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/events/evt-upd-1"):
			raw, _ := json.Marshal(eventState)
			return respond(200, string(raw)), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/events/evt-upd-1"):
			patches++
			var patch map[string]any
			f.check(json.NewDecoder(r.Body).Decode(&patch))
			for k, v := range patch {
				eventState[k] = v
			}
			return respond(200, `{"id":"evt-upd-1"}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && r.URL.Path == "/repositories/1201/issues/99":
			return respond(200, `{"number":99,"state":"open","title":"PR","body":"PR body","pull_request":{}}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && r.URL.Path == "/repositories/1201/issues/12":
			raw, _ := json.Marshal(map[string]any{
				"id": 120, "number": 12, "state": issueState, "title": issueTitle, "body": issueBody,
				"html_url": "https://github.com/org/atlas/issues/12", "updated_at": "2030-05-01T12:00:00Z",
			})
			return respond(200, string(raw)), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodPatch && r.URL.Path == "/repositories/1201/issues/12":
			ghPatches++
			var patch struct{ Title, Body, State string }
			f.check(json.NewDecoder(r.Body).Decode(&patch))
			issueTitle, issueBody, issueState = patch.Title, patch.Body, patch.State
			return respond(200, `{"number":12}`), nil
		}
		return f.provider(r)
	})

	// 1. Standalone preview works with empty payload; unsupported tools & conflict/PR guards reject cleanly.
	var previewRes struct{ Tool string }
	f.user.call("POST", "runs", map[string]any{"tool": "calendar.update", "preview": true, "payload": map[string]any{}}, 200, &previewRes)
	if previewRes.Tool != "calendar.update" {
		t.Fatalf("expected calendar.update preview, got %+v", previewRes)
	}
	f.user.call("POST", "runs", map[string]any{"tool": "file.delete", "payload": map[string]any{}}, 400, nil)
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.update",
		"payload": map[string]any{"title": "Review Atlas", "start": conflictSlot.Format(time.RFC3339), "timezone": "UTC"},
	}, 409, nil)
	f.user.call("POST", "runs", map[string]any{
		"tool":    "github.issue.update",
		"payload": map[string]any{"repository": "org/atlas", "number": "99", "status": "closed"},
	}, 409, nil)

	// 1b. End-only calendar.update preserves existing start time during preparation.
	extendedEnd := end.Add(15 * time.Minute)
	var endOnlyRes struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.update",
		"payload": map[string]any{"eventId": "evt-upd-1", "end": extendedEnd.Format(time.RFC3339), "timezone": "UTC"},
	}, 201, &endOnlyRes)
	var endOnlyView struct {
		State   string
		Payload action
	}
	f.user.call("GET", "runs/"+endOnlyRes.ID, nil, 200, &endOnlyView)
	if endOnlyView.Payload.Start != start.Format(time.RFC3339) || endOnlyView.Payload.End != extendedEnd.Format(time.RFC3339) {
		t.Fatalf("expected end-only update to preserve start=%s, got %+v", start.Format(time.RFC3339), endOnlyView.Payload)
	}
	// If another meeting appears before execution, worker recheck blocks PATCH and marks run failed.
	lateConflict = true
	f.user.call("POST", "runs/"+endOnlyRes.ID+"/approve", map[string]string{"hash": endOnlyRes.Hash}, 200, nil)
	f.work()
	f.user.call("GET", "runs/"+endOnlyRes.ID, nil, 200, &endOnlyView)
	if endOnlyView.State != "failed" || patches != 0 {
		t.Fatalf("expected execution-time conflict to fail without PATCH, got state=%s patches=%d", endOnlyView.State, patches)
	}
	lateConflict = false

	// 1c. Sub-interval inner meeting inside target's original window still blocks reschedule by identity, while durationMinutes-only updates extend from existing start.
	innerConflict = true
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.update",
		"payload": map[string]any{"eventId": "evt-upd-1", "start": newStart.Format(time.RFC3339), "end": newEnd.Format(time.RFC3339), "timezone": "UTC"},
	}, 409, nil)
	innerConflict = false
	durWF := f.request(workflowInput{
		Goal: "Extend meeting duration",
		Steps: []workflowStepInput{
			{Tool: "calendar.update", DurationMinutes: 60, Payload: action{EventID: "evt-upd-1", Timezone: "UTC"}},
		},
	})
	durView := f.load(durWF, "awaiting_approval", "approval")
	if durView.Steps[0].Payload.Start != start.Format(time.RFC3339) || durView.Steps[0].Payload.End != start.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("expected durationMinutes-only update to extend from existing start=%s, got %+v", start.Format(time.RFC3339), durView.Steps[0].Payload)
	}

	// 1d. Ongoing meeting (start in the past, end in the future) allows extending end time; intervening calendar/issue edits abort PATCH before execution.
	var ongoingRes struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.update",
		"payload": map[string]any{"eventId": "evt-ongoing", "end": ongoingEnd.Add(30 * time.Minute).Format(time.RFC3339), "timezone": "UTC"},
	}, 201, &ongoingRes)
	var staleCalRes struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.update",
		"payload": map[string]any{"eventId": "evt-upd-1", "start": newStart.Format(time.RFC3339), "end": newEnd.Format(time.RFC3339), "timezone": "UTC"},
	}, 201, &staleCalRes)
	eventState["description"] = "Organizer updated agenda before execution."
	f.user.call("POST", "runs/"+staleCalRes.ID+"/approve", map[string]string{"hash": staleCalRes.Hash}, 200, nil)
	f.work()
	var staleCalView struct{ State string }
	f.user.call("GET", "runs/"+staleCalRes.ID, nil, 200, &staleCalView)
	if staleCalView.State != "failed" || patches != 0 {
		t.Fatalf("expected intervening calendar edit to abort PATCH cleanly, got state=%s patches=%d", staleCalView.State, patches)
	}
	eventState["description"] = "Pre-launch check."
	var staleIssueRes struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "github.issue.update",
		"payload": map[string]any{"repository": "org/atlas", "number": "12", "status": "closed"},
	}, 201, &staleIssueRes)
	issueTitle = "Atlas launch checklist (collaborator edit)"
	f.user.call("POST", "runs/"+staleIssueRes.ID+"/approve", map[string]string{"hash": staleIssueRes.Hash}, 200, nil)
	f.work()
	var staleIssueView struct{ State string }
	f.user.call("GET", "runs/"+staleIssueRes.ID, nil, 200, &staleIssueView)
	if staleIssueView.State != "failed" || ghPatches != 0 {
		t.Fatalf("expected intervening collaborator issue edit to abort PATCH cleanly, got state=%s patches=%d", staleIssueView.State, ghPatches)
	}
	issueTitle = "Atlas launch checklist"

	// 1e. workflowModelSchema advertises calendar.update and github.issue.update for goal-only workflow planning.
	schemaRaw, _ := json.Marshal(workflowModelSchema(nil))
	if !strings.Contains(string(schemaRaw), `"calendar.update"`) || !strings.Contains(string(schemaRaw), `"github.issue.update"`) {
		t.Fatalf("expected goal-only workflowModelSchema to include calendar.update and github.issue.update")
	}

	// 2. Reschedule Review Atlas onto overlapping newStart (duration preserved) + close GitHub #12 in one workflow.
	wf := f.request(workflowInput{
		Goal: "Reschedule Review Atlas and close issue 12",
		Steps: []workflowStepInput{
			{Tool: "calendar.update", Payload: action{Title: "Review Atlas", Start: newStart.Format(time.RFC3339), Timezone: "UTC"}},
			{Tool: "github.issue.update", Payload: action{Repository: "org/atlas", Number: "12", Status: "closed"}},
		},
	})
	f.decide(wf, "approve", 200)
	f.work()
	f.work()
	view := f.load(wf, "completed", "verified", "verified")
	if view.Steps[0].Payload.End != newEnd.Format(time.RFC3339) || view.Steps[1].Payload.Title != "Atlas launch checklist" {
		t.Fatalf("unexpected resolved payloads: cal=%+v gh=%+v", view.Steps[0].Payload, view.Steps[1].Payload)
	}

	var priorSchedule, ghMetaState string
	var schedChanged bool
	f.check(f.a.db.QueryRow(ctx, `SELECT prior_schedule, schedule_changed_at IS NOT NULL FROM sources WHERE owner=$1 AND connection=$2 AND remote_id='primary:evt-upd-1'`,
		f.user.owner, calConn).Scan(&priorSchedule, &schedChanged))
	f.check(f.a.db.QueryRow(ctx, `SELECT metadata->>'State' FROM sources WHERE owner=$1 AND connection=$2 AND remote_id='org/atlas#12'`,
		f.user.owner, ghConn).Scan(&ghMetaState))
	if priorSchedule != start.Format(time.RFC3339) || !schedChanged || ghMetaState != "closed" {
		t.Fatalf("expected synced schedule change & closed issue metadata, got prior=%q changed=%v ghState=%q", priorSchedule, schedChanged, ghMetaState)
	}
}
