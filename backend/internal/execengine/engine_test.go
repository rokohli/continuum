package execengine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"continuum/internal/core"
	"continuum/internal/tools"
)

type fakeExecutionEngine struct {
	name          string
	configured    bool
	ownerAllowed  bool
	repos         []string
	registry      core.CodingRegistry
	caps          EngineCapabilities
	dispatched    map[string]DispatchRequest
	receipts      map[string]struct {
		out   StepOutcome
		state string
		err   error
	}
	events    map[string][]CodingEvent
	cancelled []string
}

func newFakeEngine() *fakeExecutionEngine {
	return &fakeExecutionEngine{
		name:         "fake",
		configured:   true,
		ownerAllowed: true,
		repos:        []string{"acme/app"},
		dispatched:   map[string]DispatchRequest{},
		receipts: map[string]struct {
			out   StepOutcome
			state string
			err   error
		}{},
		events: map[string][]CodingEvent{},
	}
}

func (f *fakeExecutionEngine) Name() string                      { return f.name }
func (f *fakeExecutionEngine) Configured() bool                  { return f.configured }
func (f *fakeExecutionEngine) OwnerAllowed(string) bool          { return f.ownerAllowed }
func (f *fakeExecutionEngine) Repositories() []string            { return append([]string(nil), f.repos...) }
func (f *fakeExecutionEngine) AllowedRepo(repo string) bool      { return core.ContainsFold(f.repos, repo) }
func (f *fakeExecutionEngine) LoadRegistry() core.CodingRegistry { return f.registry }
func (f *fakeExecutionEngine) Capabilities(string) EngineCapabilities {
	return f.caps
}
func (f *fakeExecutionEngine) DispatchTarget(runID string) string { return "fake://" + runID }
func (f *fakeExecutionEngine) HasDispatch(target string) (bool, error) {
	_, ok := f.dispatched[target]
	return ok, nil
}
func (f *fakeExecutionEngine) Dispatch(_ context.Context, req DispatchRequest) error {
	target := req.Path
	if target == "" {
		target = f.DispatchTarget(req.RunID)
	}
	f.dispatched[target] = req
	return nil
}
func (f *fakeExecutionEngine) HasReceipt(runID string) (bool, error) {
	_, ok := f.receipts[runID]
	return ok, nil
}
func (f *fakeExecutionEngine) ReadEvents(_ context.Context, runID string, offset int) ([]CodingEvent, error) {
	evs := f.events[runID]
	if offset >= len(evs) {
		return nil, nil
	}
	return evs[offset:], nil
}
func (f *fakeExecutionEngine) Cancel(_ context.Context, runID string) error {
	f.cancelled = append(f.cancelled, runID)
	return nil
}
func (f *fakeExecutionEngine) ReadReceipt(_ context.Context, r tools.RunRecord) (StepOutcome, string, error) {
	rec, ok := f.receipts[r.ID]
	if !ok {
		return StepOutcome{}, "", os.ErrNotExist
	}
	return rec.out, rec.state, rec.err
}
func (f *fakeExecutionEngine) VerifyArtifact(runID, repo, expectedBase string, result map[string]any) (core.CodingArtifact, string, error) {
	return VerifyCodingOutcomeArtifact(runID, repo, expectedBase, result)
}

func TestSpoolRunnerAdapterLifecycleAndArtifactVerification(t *testing.T) {
	spool := t.TempDir()
	owner := "owner-1"
	repo := "acme/app"
	base := strings.Repeat("a", 40)
	runID := "11111111-1111-4111-8111-111111111111"

	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_OWNER_ID", owner)
	t.Setenv("CODING_REPOSITORIES", repo)
	t.Setenv("CODING_REGISTRY", filepath.Join(spool, "registry", "status.json"))

	now := time.Now().UTC().Truncate(time.Second)
	reg := core.CodingRegistry{
		UpdatedAt:    now,
		Repositories: map[string]string{repo: base},
		Providers: []core.CodingRunnerProvider{
			{Agent: "codex", Model: "gpt-5", Intents: []string{"coding"}},
		},
	}
	regPath := filepath.Join(spool, "registry", "status.json")
	if err := os.MkdirAll(filepath.Dir(regPath), 0700); err != nil {
		t.Fatal(err)
	}
	regBytes, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regPath, regBytes, 0600); err != nil {
		t.Fatal(err)
	}

	eng := NewSpoolRunnerAdapter()
	if eng.Name() != "spool" {
		t.Fatalf("unexpected name: %q", eng.Name())
	}
	if !eng.Configured() || !eng.OwnerAllowed(owner) || eng.OwnerAllowed("other") {
		t.Fatal("unexpected configured/ownerAllowed state")
	}
	if !eng.AllowedRepo("ACME/APP") || eng.AllowedRepo("other/repo") {
		t.Fatal("unexpected repo allowlist check")
	}

	caps := eng.Capabilities(owner)
	if !caps.Enabled || !caps.Available || len(caps.Repositories) != 1 || len(caps.Providers) != 1 {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}

	ctx := context.Background()

	// Cancel before dispatch is idempotent.
	if err := eng.Cancel(ctx, runID); err != nil {
		t.Fatalf("pre-dispatch cancel failed: %v", err)
	}

	target := eng.DispatchTarget(runID)
	if ok, err := eng.HasDispatch(target); err != nil || ok {
		t.Fatalf("expected no dispatch yet: ok=%v err=%v", ok, err)
	}

	if err := eng.Dispatch(ctx, DispatchRequest{
		RunID: runID,
		Kind:  "run",
		Envelope: map[string]any{
			"id":       runID,
			"artifact": nil,
			"action":   map[string]any{"repository": repo},
		},
	}); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if ok, err := eng.HasDispatch(target); err != nil || !ok {
		t.Fatalf("expected dispatch present: ok=%v err=%v", ok, err)
	}
	rawReq, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	var decodedReq map[string]any
	if err := json.Unmarshal(rawReq, &decodedReq); err != nil {
		t.Fatal(err)
	}
	if _, hasArtifact := decodedReq["artifact"]; hasArtifact {
		t.Fatalf("expected nil artifact key to be stripped from request.json: %s", string(rawReq))
	}

	// Cancel creates the cancel marker file.
	if err := eng.Cancel(ctx, runID); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(spool, runID, "cancel")); err != nil {
		t.Fatalf("expected cancel file: %v", err)
	}

	// Events streaming handles missing file, offset slicing, and trailing partial line.
	evs, err := eng.ReadEvents(ctx, runID, 0)
	if err != nil || len(evs) != 0 {
		t.Fatalf("expected empty events before file exists: %v %v", evs, err)
	}
	ndjson := `{"stage":"sandbox","at":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"stage":"provider_started","phase":"Running Codex","at":"2026-01-01T00:00:01Z"}` + "\n" +
		`{"stage":"partial"`
	if err := os.WriteFile(filepath.Join(spool, runID, "events.ndjson"), []byte(ndjson), 0600); err != nil {
		t.Fatal(err)
	}
	evs, err = eng.ReadEvents(ctx, runID, 0)
	if err != nil || len(evs) != 2 {
		t.Fatalf("expected 2 normalized events, got len=%d err=%v", len(evs), err)
	}
	if evs[0].Stage != "sandbox" || evs[1].Phase != "Running Codex" {
		t.Fatalf("unexpected events: %+v", evs)
	}
	evs, err = eng.ReadEvents(ctx, runID, 1)
	if err != nil || len(evs) != 1 || evs[0].Stage != "provider_started" {
		t.Fatalf("expected offset=1 to return 1 event, got %+v err=%v", evs, err)
	}

	// Pending receipt returns os.ErrNotExist.
	runRec := tools.RunRecord{
		ID:      runID,
		Owner:   owner,
		Tool:    "coding.run",
		Payload: tools.Action{Repository: repo, Base: base, Agent: "codex", Model: "gpt-5"},
	}
	if has, err := eng.HasReceipt(runID); err != nil || has {
		t.Fatalf("expected no receipt yet: has=%v err=%v", has, err)
	}
	if _, _, err := eng.ReadReceipt(ctx, runRec); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for pending receipt, got %v", err)
	}

	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n"
	digest := core.Digest([]byte(diff))
	resPayload := map[string]any{
		"status": "observed",
		"result": map[string]any{
			"base":     base,
			"provider": "codex",
			"model":    "gpt-5",
			"summary":  "Updated a.go",
			"diff":     diff,
			"files":    []string{"a.go"},
		},
	}
	resBytes, err := json.Marshal(resPayload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, runID, "result.json"), resBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if has, err := eng.HasReceipt(runID); err != nil || !has {
		t.Fatalf("expected receipt present: has=%v err=%v", has, err)
	}
	out, state, err := eng.ReadReceipt(ctx, runRec)
	if err != nil || state != "observed" || out.Ref != runID {
		t.Fatalf("unexpected receipt: out=%+v state=%q err=%v", out, state, err)
	}
	art, gotDiff, err := eng.VerifyArtifact(runID, repo, base, out.Result)
	if err != nil || art.Digest != digest || art.Bytes != len(diff) || gotDiff != diff {
		t.Fatalf("unexpected artifact verification: art=%+v err=%v", art, err)
	}
}

func TestServiceUsesInjectedExecutionEngine(t *testing.T) {
	fake := newFakeEngine()
	fake.caps = EngineCapabilities{
		Enabled:      true,
		Available:    true,
		Repositories: []string{"acme/app"},
		Providers: []core.CodingRunnerProvider{
			{Agent: "codex", Model: "gpt-5", Intents: []string{"coding"}},
		},
	}
	svc := New(Deps{Engine: fake})

	// CodingInfo delegates to the injected engine.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/coding/info", nil)
	svc.CodingInfo(rec, req, "owner-1")
	if rec.Code != 200 {
		t.Fatalf("expected 200 from CodingInfo, got %d", rec.Code)
	}
	var gotCaps EngineCapabilities
	if err := json.Unmarshal(rec.Body.Bytes(), &gotCaps); err != nil {
		t.Fatal(err)
	}
	if !gotCaps.Enabled || !gotCaps.Available || len(gotCaps.Repositories) != 1 || gotCaps.Repositories[0] != "acme/app" {
		t.Fatalf("unexpected CodingInfo response: %+v", gotCaps)
	}

	// ExecuteCoding rejects unconfigured engine with failed (or uncertain if cancelled).
	fake.configured = false
	_, state, err := svc.ExecuteCoding(context.Background(), core.Job{}, tools.RunRecord{
		ID:      "22222222-2222-4222-8222-222222222222",
		Owner:   "owner-1",
		Tool:    "coding.run",
		State:   "queued",
		Payload: tools.Action{Repository: "acme/app"},
	})
	if err != nil || state != "failed" {
		t.Fatalf("expected failed when engine unconfigured, got state=%q err=%v", state, err)
	}
	_, state, err = svc.ExecuteCoding(context.Background(), core.Job{}, tools.RunRecord{
		ID:      "22222222-2222-4222-8222-222222222222",
		Owner:   "owner-1",
		Tool:    "coding.run",
		State:   "cancelled",
		Payload: tools.Action{Repository: "acme/app"},
	})
	if err != nil || state != "uncertain" {
		t.Fatalf("expected uncertain when cancelled and engine unconfigured, got state=%q err=%v", state, err)
	}

	// ExecuteCoding invokes fake.Cancel when an executing run lacks a sealed snapshot.
	fake.configured = true
	runID := "33333333-3333-4333-8333-333333333333"
	_, state, err = svc.ExecuteCoding(context.Background(), core.Job{}, tools.RunRecord{
		ID:      runID,
		Owner:   "owner-1",
		Tool:    "coding.run",
		State:   "executing",
		Payload: tools.Action{Repository: "acme/app"},
	})
	if err != nil || state != "uncertain" {
		t.Fatalf("expected uncertain for unsealed executing snapshot, got state=%q err=%v", state, err)
	}
	if len(fake.cancelled) != 1 || fake.cancelled[0] != runID {
		t.Fatalf("expected fake engine Cancel(%s), got %v", runID, fake.cancelled)
	}
}
