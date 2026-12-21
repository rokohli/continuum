//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type restartProviderFixture struct {
	mu      sync.Mutex
	fixture *personalFixture
	tool    string
	runID   string
	event   map[string]any
	writes  int
}

func isRestartFixtureWrite(r *http.Request) bool {
	return r.Method != http.MethodGet && !strings.HasSuffix(r.URL.Path, "/freeBusy")
}

func (p *restartProviderFixture) roundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	response, err := p.respond(r)
	if err == nil && response.StatusCode >= 200 && response.StatusCode < 300 && isRestartFixtureWrite(r) {
		p.writes++
	}
	return response, err
}

func (p *restartProviderFixture) writeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.writes
}

func (p *restartProviderFixture) respond(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/freeBusy") {
		return respond(200, `{"calendars":{"owner@example.test":{"busy":[]}}}`), nil
	}
	switch p.tool {
	case "email.draft":
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/drafts") {
			if r.URL.Query().Get("q") != "rfc822msgid:"+strings.Trim(mailKey(p.runID), "<>") {
				return nil, errors.New("draft recovery used the wrong message ID")
			}
			return respond(200, `{"drafts":[{"id":"draft-1"}]}`), nil
		}
	case "calendar.update", "calendar.delete":
		return p.calendar(r)
	case "github.issue", "github.comment":
		return p.github(r)
	}
	return p.fixture.provider(r)
}

func (p *restartProviderFixture) calendar(r *http.Request) (*http.Response, error) {
	const events = "/calendar/v3/calendars/primary/events"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == events:
		if r.URL.Query().Get("fields") == "accessRole" {
			return respond(200, `{"accessRole":"writer"}`), nil
		}
		return restartFixtureJSON(map[string]any{"items": []any{p.event}})
	case r.URL.Path == events+"/reviewed-event":
		switch r.Method {
		case http.MethodGet:
			if p.event["status"] == "cancelled" {
				return respond(410, `{}`), nil
			}
			return restartFixtureJSON(p.event)
		case http.MethodPatch:
			if p.tool != "calendar.update" {
				break
			}
			if err := json.NewDecoder(r.Body).Decode(&p.event); err != nil {
				return nil, err
			}
			return respond(200, `{"id":"reviewed-event"}`), nil
		case http.MethodDelete:
			if p.tool != "calendar.delete" {
				break
			}
			p.event["status"] = "cancelled"
			return respond(204, ""), nil
		}
	}
	return nil, fmt.Errorf("unexpected Calendar fixture request %s %s", r.Method, r.URL)
}

func (p *restartProviderFixture) github(r *http.Request) (*http.Response, error) {
	if res := githubRepositoryFixture(r, "org/atlas", 1201); res != nil {
		return res, nil
	}
	collection := "/repositories/1201/issues"
	if p.tool == "github.comment" {
		collection += "/42/comments"
	}
	if r.URL.Host == "api.github.com" && r.URL.Path == collection {
		switch r.Method {
		case http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&p.event); err != nil {
				return nil, err
			}
			p.event["id"], p.event["number"] = 77, 42
			p.event["issue_url"] = ghBase + "/repos/org/atlas/issues/42"
			return restartFixtureJSON(p.event)
		case http.MethodGet:
			return restartFixtureJSON([]any{p.event})
		}
	}
	return nil, fmt.Errorf("unexpected GitHub fixture request %s %s", r.Method, r.URL)
}

func restartFixtureJSON(value any) (*http.Response, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return respond(200, string(raw)), nil
}

func restartFixtureBridge(t *testing.T, provider http.RoundTripper) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target, err := url.Parse(r.Header.Get("X-Restart-Fixture-Target"))
		if err != nil || target.Scheme != "https" {
			http.Error(w, "invalid fixture target", 400)
			return
		}
		r.URL, r.Host = target, target.Host
		res, err := provider.RoundTrip(r)
		if err != nil {
			t.Error(err)
			http.Error(w, "unexpected fixture request", 500)
			return
		}
		defer res.Body.Close()
		for key, values := range res.Header {
			w.Header()[key] = values
		}
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func stopRestartFixtureWorker(t *testing.T, bridge, mode, target string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRestartFixtureWorker$")
	cmd.Env = append(os.Environ(), "CONTINUUM_RESTART_FIXTURE_MODE="+mode,
		"CONTINUUM_RESTART_FIXTURE_BRIDGE="+bridge, "CONTINUUM_RESTART_FIXTURE_TARGET="+target)
	output, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 75 {
		t.Fatalf("worker did not exit at the %s checkpoint: %v %s", mode, err, output)
	}
}

func restartFixtureJob(t *testing.T, a *app, target string) job {
	t.Helper()
	var j job
	err := a.db.QueryRow(t.Context(), `UPDATE jobs SET lease_until=now()+interval '30 seconds',lease_token=gen_random_uuid(),attempts=attempts+1
 WHERE kind='run' AND target=$1 AND active AND (lease_until IS NULL OR lease_until<=now())
 RETURNING id,owner,kind,target,lease_token,attempts`, target).Scan(&j.id, &j.owner, &j.kind, &j.target, &j.lease, &j.attempt)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func expireRestartFixtureLease(f *personalFixture, target string) {
	f.t.Helper()
	_, err := f.a.db.Exec(f.t.Context(), `UPDATE jobs SET lease_until=now()-interval '1 second',available_at=now()-interval '1 second'
 WHERE owner=$1 AND target=$2 AND active`, f.user.owner, target)
	f.check(err)
}

func TestRestartFixtureWorker(t *testing.T) {
	mode := os.Getenv("CONTINUUM_RESTART_FIXTURE_MODE")
	if mode == "" {
		return
	}
	a := fixtureApp(t)
	bridge, target := os.Getenv("CONTINUUM_RESTART_FIXTURE_BRIDGE"), os.Getenv("CONTINUUM_RESTART_FIXTURE_TARGET")
	if mode == "file" || mode == "file_staged" {
		mutateRestartFixtureFile(t, a, target, mode == "file")
		os.Exit(75)
	}
	bridgeURL, err := url.Parse(bridge)
	if err != nil || bridgeURL.Hostname() != "127.0.0.1" {
		t.Fatalf("expected a loopback fixture bridge: %q", bridge)
	}
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		request := r.Clone(r.Context())
		request.Header.Set("X-Restart-Fixture-Target", r.URL.String())
		request.URL, request.Host = bridgeURL, bridgeURL.Host
		res, err := http.DefaultTransport.RoundTrip(request)
		if err == nil && mode == "write" && isRestartFixtureWrite(r) && res.StatusCode >= 200 && res.StatusCode < 300 {
			os.Exit(75)
		}
		return res, err
	})
	if mode == "write" {
		if err := a.workOne(t.Context()); err != nil {
			t.Fatal(err)
		}
		t.Fatal("the provider did not accept a write")
	}
	if err := a.execute(t.Context(), restartFixtureJob(t, a, target)); err != nil {
		t.Fatal(err)
	}
	// The result and next-step enqueue committed, but finishJob has not run.
	os.Exit(75)
}

func TestProviderRecoveryRestartMatrix(t *testing.T) {
	for _, tc := range []struct {
		tool, expiry string
	}{
		{tool: "email.draft"},
		{tool: "calendar.create"},
		{tool: "calendar.update"},
		{tool: "calendar.delete"},
		{tool: "github.issue"},
		{tool: "github.comment"},
		{tool: "calendar.create", expiry: "before receipt"},
		{tool: "calendar.create", expiry: "after receipt"},
	} {
		name := tc.tool
		if tc.expiry != "" {
			name += " expiry " + tc.expiry
		}
		t.Run(name, func(t *testing.T) {
			f := newPersonalFixture(t)
			ctx := t.Context()
			f.connection("github", "", []string{"org/atlas"})
			f.deferProviderSync()
			provider := &restartProviderFixture{fixture: f, tool: tc.tool}
			f.a.client.Transport = transport(provider.roundTrip)
			step := restartFixtureStep(provider)
			var workflow fixtureWorkflow
			var standalone struct{ ID, Hash string }
			if tc.tool == "github.comment" {
				f.user.call("POST", "runs", map[string]any{"tool": step.Tool, "payload": step.Payload}, 201, &standalone)
				provider.runID = standalone.ID
				f.user.call("POST", "runs/"+standalone.ID+"/approve", map[string]string{"hash": standalone.Hash}, 200, nil)
			} else {
				steps := []workflowStepInput{
					documentStep("file.create", "work/before.md", "Verified first"), step,
					documentStep("file.create", "work/after.md", "Released after recovery"),
				}
				if tc.expiry != "" {
					steps = append(steps, documentStep("file.create", "work/last.md", "Expired tail"))
				}
				workflow = f.plan(steps...)
				view := f.load(workflow, "awaiting_approval", repeatFixtureState("approval", len(steps))...)
				provider.runID = view.Steps[1].ID
				f.decide(workflow, "approve", 200)
				f.work()
			}

			bridge := restartFixtureBridge(t, f.a.client.Transport)
			stopRestartFixtureWorker(t, bridge, "write", provider.runID)
			assertRestartFixtureRun(f, provider.runID, "executing", false)
			if provider.writeCount() != 1 {
				t.Fatal("expected one accepted provider write before process exit")
			}
			expireWorkflow := func() {
				_, err := f.a.db.Exec(ctx, `UPDATE workflows SET expires_at=now()-interval '1 second' WHERE owner=$1 AND id=$2`, f.user.owner, workflow.ID)
				f.check(err)
			}
			if tc.expiry == "before receipt" {
				expireWorkflow()
			}
			expireRestartFixtureLease(f, provider.runID)
			stopRestartFixtureWorker(t, bridge, "receipt", provider.runID)
			assertRestartFixtureRun(f, provider.runID, "verified", true)
			if tc.expiry == "before receipt" {
				f.load(workflow, "partially_completed", "verified", "verified", "expired", "expired")
			} else if tc.expiry == "after receipt" {
				f.load(workflow, "running", "verified", "verified", "queued", "approval")
				expireWorkflow()
				_, err := f.a.db.Exec(ctx, `UPDATE runs SET execute_until=now()-interval '1 second'
 WHERE owner=$1 AND workflow=$2 AND state='queued'`, f.user.owner, workflow.ID)
				f.check(err)
			} else if workflow.ID != "" {
				f.load(workflow, "running", "verified", "verified", "queued")
			}
			expireRestartFixtureLease(f, provider.runID)
			f.work()
			if tc.expiry != "" {
				if tc.expiry == "after receipt" {
					f.work()
				}
				f.load(workflow, "partially_completed", "verified", "verified", "expired", "expired")
				_, status, err := f.a.homeProposal(ctx, f.user.owner, workflow.ID)
				f.check(err)
				var home struct{ State string }
				f.check(json.Unmarshal(status, &home))
				if home.State != "partially_completed" {
					t.Fatalf("Home reported %q after the remaining approval expired", home.State)
				}
				for _, name := range []string{"after.md", "last.md"} {
					if _, err := os.Stat(filepath.Join(f.root, "work", name)); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("expired step wrote %s: %v", name, err)
					}
				}
			} else if workflow.ID != "" {
				f.load(workflow, "running", "verified", "verified", "queued")
				f.work()
				f.load(workflow, "completed", "verified", "verified", "verified")
			}
			assertRestartFixtureRun(f, provider.runID, "verified", true)
			if provider.writeCount() != 1 {
				t.Fatalf("worker replayed a provider write: %d writes", provider.writeCount())
			}
		})
	}
}

func assertRestartFixtureRun(f *personalFixture, runID, want string, verified bool) {
	f.t.Helper()
	var state, ref string
	var receipts int
	err := f.a.db.QueryRow(f.t.Context(), `SELECT state,provider_ref,(SELECT count(*) FROM run_events e
 WHERE (e.owner,e.run)=(r.owner,r.id) AND e.stage='verified') FROM runs r WHERE owner=$1 AND id=$2`,
		f.user.owner, runID).Scan(&state, &ref, &receipts)
	f.check(err)
	if state != want || verified && (receipts != 1 || ref == "") || !verified && (receipts != 0 || ref != "") {
		f.t.Fatalf("unexpected persisted outcome: state=%s ref=%q verified receipts=%d", state, ref, receipts)
	}
}

func repeatFixtureState(state string, n int) []string {
	states := make([]string, n)
	for i := range states {
		states[i] = state
	}
	return states
}

func restartFixtureStep(p *restartProviderFixture) workflowStepInput {
	step := workflowStepInput{Tool: p.tool}
	switch p.tool {
	case "email.draft":
		step.Payload = action{To: "recipient@example.test", Subject: "Review Atlas", Body: "Draft after the first step."}
	case "calendar.create":
		return eventStep()
	case "calendar.update", "calendar.delete":
		start := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)
		p.event = map[string]any{
			"id": "reviewed-event", "status": "confirmed", "summary": "Review Atlas", "description": "Existing event",
			"start": map[string]string{"dateTime": start.Format(time.RFC3339), "timeZone": "UTC"},
			"end":   map[string]string{"dateTime": start.Add(time.Hour).Format(time.RFC3339), "timeZone": "UTC"},
		}
		step.Payload = action{Calendar: "primary", Title: "Review Atlas", EventID: "reviewed-event"}
		if p.tool == "calendar.update" {
			step.Payload.Start = start.Add(time.Hour).Format(time.RFC3339)
			step.Payload.Timezone = "UTC"
		}
	case "github.issue":
		step.Payload = action{Repository: "org/atlas", Title: "Review Atlas", Body: "File the follow-up."}
	case "github.comment":
		step.Payload = action{Repository: "org/atlas", Number: "42", Body: "Post the follow-up."}
	}
	return step
}
