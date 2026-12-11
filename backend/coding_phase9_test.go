package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodingRoutingSealsProviderFallbackAndHandoffs(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	const repo = "fixture/project"
	const base = "1111111111111111111111111111111111111111"
	spool := t.TempDir()
	path := filepath.Join(spool, "status.json")
	t.Setenv("CODING_OWNER_ID", user.owner)
	t.Setenv("CODING_REPOSITORIES", repo)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", path)
	registry := codingRegistry{
		UpdatedAt: time.Now(), Repositories: map[string]string{repo: base},
		Providers: []codingRunnerProvider{
			{Agent: "codex", Model: "fixture-codex", Intents: []string{"review"}},
			{Agent: "claude", Model: "fixture-claude", Intents: []string{"review"}},
			{Agent: "grok", Model: "fixture-grok", Intents: []string{"review"}, Experimental: true},
		},
	}
	publish := func() {
		t.Helper()
		b, err := json.Marshal(registry)
		if err == nil {
			err = atomicFile(path, b)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	publish()
	if _, err := a.db.Exec(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,outcome)
 SELECT $1,'coding.run','{"intent":"review"}','fixture',
 CASE WHEN p.agent='codex' AND i=1 THEN 'failed' ELSE 'observed' END,
 jsonb_build_object('provider',p.agent,'model','fixture-'||p.agent,'elapsedMs',75)
 FROM (VALUES ('codex'),('claude')) p(agent) CROSS JOIN generate_series(1,3) i`, user.owner); err != nil {
		t.Fatal(err)
	}
	var project string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name)
 VALUES($1,'repository',$2,$2) RETURNING id`, user.owner, repo).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider) VALUES($1,'codex') RETURNING id
 ), note AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'fixture-handoff','agent_handoff','Prior review','private fixture body','',now(),
 '{"Handoff":{"summary":"Reviewed branch coverage."}}','fixture'
 FROM c
 RETURNING id
 ) INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,note.id,$2,'agent_reported' FROM note`, user.owner, project); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `WITH inserted AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT s.owner,s.connection,'recent-'||i,'agent_handoff','Invoice layout '||i,'','',now()+i*interval '1 second',
 '{"Handoff":{"summary":"Changed invoice margins."}}','recent-'||i
 FROM sources s CROSS JOIN generate_series(1,3) i WHERE s.owner=$1 AND s.remote_id='fixture-handoff'
 RETURNING id
 ) INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,id,$2,'agent_reported' FROM inserted`, user.owner, project); err != nil {
		t.Fatal(err)
	}
	input := action{Repository: repo, Intent: "review", Prompt: "Check branch coverage in this fixture", Agent: "auto", FallbackAgent: "grok", ProjectContext: "unsealed"}
	var run struct{ ID, Hash string }
	user.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": input}, 201, &run)
	var reviewed struct{ Payload action }
	user.call("GET", "runs/"+run.ID, nil, 200, &reviewed)
	p := reviewed.Payload
	if p.Base != base || p.Agent != "claude" || p.Model != "fixture-claude" ||
		p.FallbackAgent != "codex" || p.FallbackModel != "fixture-codex" ||
		!strings.HasPrefix(p.ProjectContext, "Prior review") || !strings.Contains(p.ProjectContext, "Reviewed branch coverage.") ||
		strings.Contains(p.ProjectContext, "unsealed") || strings.Contains(p.ProjectContext, "private fixture body") {
		t.Fatalf("unexpected review payload: %+v", p)
	}
	user.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": "changed"}, 409, nil)
	other.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": input}, 403, nil)
	input.Agent = "codex"
	user.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": input}, 201, &run)
	reviewed.Payload = action{}
	user.call("GET", "runs/"+run.ID, nil, 200, &reviewed)
	if reviewed.Payload.Agent != "codex" || reviewed.Payload.FallbackAgent != "" {
		t.Fatalf("explicit override changed: %+v", reviewed.Payload)
	}
	zero := int64(0)
	registry.Providers[0].QuotaRemaining = &zero
	publish()
	if _, err := a.db.Exec(t.Context(), `INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT owner,source,entity,'excluded' FROM source_entities WHERE owner=$1 AND entity=$2`, user.owner, project); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,outcome)
 SELECT $1,'coding.run',jsonb_build_object('repository',repo),'fixture',state,
 jsonb_build_object('provider','codex','summary',report,'diff','private patch')
 FROM (VALUES ($2::text,'observed','Prior runner report'),($2,'failed','Failed report'),
 ('other/project','observed','Other repository report')) AS receipts(repo,state,report)`, user.owner, repo); err != nil {
		t.Fatal(err)
	}
	input.Agent = "auto"
	user.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": input}, 201, &run)
	reviewed.Payload = action{}
	user.call("GET", "runs/"+run.ID, nil, 200, &reviewed)
	context := reviewed.Payload.ProjectContext
	if reviewed.Payload.Agent != "claude" || reviewed.Payload.FallbackAgent != "" ||
		!strings.Contains(context, "[run ") || !strings.Contains(context, "Prior runner report") ||
		strings.Contains(context, "Prior review") || strings.Contains(context, "Failed report") ||
		strings.Contains(context, "Other repository report") || strings.Contains(context, "private patch") {
		t.Fatalf("unexpected fallback or handoff context: %+v", reviewed.Payload)
	}
	input.Agent = "codex"
	user.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": input}, 409, nil)
	registry.UpdatedAt = time.Now().Add(-3 * time.Minute)
	publish()
	user.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": input}, 409, nil)
}

func TestCodingLegacyApprovalAndUncertainCancellation(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	t.Setenv("CODING_OWNER_ID", user.owner)
	t.Setenv("CODING_REPOSITORIES", "fixture/project")
	t.Setenv("CODING_SPOOL", t.TempDir())
	p := action{Base: "1111111111111111111111111111111111111111", Agent: "codex", Repository: "fixture/project"}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	hash := digest(raw)
	run := runRecord{Owner: user.owner, Tool: "coding.run", Payload: p}
	if err := a.db.QueryRow(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state)
 VALUES($1,'coding.run',$2,$3,'approval') RETURNING id`, user.owner, raw, hash).Scan(&run.ID); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": hash}, 409, nil)
	if _, state, err := a.executeCoding(ctx, job{}, run); err != nil || state != "failed" {
		t.Fatalf("dispatched model-less action: state=%q error=%v", state, err)
	}
	user.call("POST", "runs/"+run.ID+"/cancel", map[string]string{"hash": hash}, 200, nil)
	var j job
	if err := a.db.QueryRow(ctx, `INSERT INTO jobs(owner,kind,target,lease_token,lease_until)
 VALUES($1,'run',$2,gen_random_uuid(),now()+interval '1 minute') RETURNING id,lease_token`, user.owner, run.ID).Scan(&j.id, &j.lease); err != nil {
		t.Fatal(err)
	}
	if err := a.finishRun(ctx, j, run, "uncertain", effect{result: map[string]any{"error": "Sandbox stop could not be confirmed"}}); err != nil {
		t.Fatal(err)
	}
	var state, stage string
	if err := a.db.QueryRow(ctx, `SELECT state,(SELECT stage FROM run_events e WHERE e.run=r.id ORDER BY e.id DESC LIMIT 1)
 FROM runs r WHERE r.owner=$1 AND r.id=$2`, user.owner, run.ID).Scan(&state, &stage); err != nil || state != "uncertain" || stage != "uncertain" {
		t.Fatalf("outcome state=%q timeline stage=%q error=%v", state, stage, err)
	}
}

func TestCodingDispatchRechecksApprovalBeforePublishing(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	r := runRecord{Owner: user.owner, Tool: "coding.run", Payload: action{Minutes: 10}, Automatic: true}
	if err := a.db.QueryRow(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state,started_at)
 VALUES($1,'coding.run','{}','fixture','executing',now()) RETURNING id`, r.Owner).Scan(&r.ID); err != nil {
		t.Fatal(err)
	}
	var j job
	if err := a.db.QueryRow(ctx, `INSERT INTO jobs(owner,kind,target,lease_token,lease_until)
 VALUES($1,'run',$2,gen_random_uuid(),now()+interval '1 minute') RETURNING id,lease_token`, r.Owner, r.ID).Scan(&j.id, &j.lease); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "request.json")
	if _, _, err := a.dispatchCoding(ctx, j, r, path); !errors.Is(err, errAutomaticApprovalChanged) {
		t.Fatalf("expected the current Ask policy to prevent dispatch, got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a runner request was published under Ask: %v", err)
	}
	if err := os.WriteFile(path, []byte("already published"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, state, err := a.dispatchCoding(ctx, j, r, path); err != nil || state != "executing" {
		t.Fatalf("already dispatched work could not be read back: state=%s error=%v", state, err)
	}
}

func TestCodingCancellationReceiptAfterWorkerFailure(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	makeRun := func(state string, started bool) string {
		t.Helper()
		var id string
		if err := a.db.QueryRow(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state,started_at)
 VALUES($1,'coding.run','{}','fixture',$2,CASE WHEN $3 THEN now() END) RETURNING id`, user.owner, state, started).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	pending, confirmed, unstarted := makeRun("executing", true), makeRun("cancelled", true), makeRun("queued", false)
	if _, err := a.db.Exec(ctx, `UPDATE runs SET outcome='{"summary":"Sandbox stop confirmed","diff":"private patch"}'
 WHERE owner=$1 AND id=$2`, user.owner, confirmed); err != nil {
		t.Fatal(err)
	}
	var response struct{ State string }
	user.call("POST", "runs/"+pending+"/cancel", map[string]string{"hash": "fixture"}, 200, &response)
	if response.State != "cancelling" {
		t.Fatalf("cancel request reported completion: %q", response.State)
	}
	user.call("POST", "runs/"+unstarted+"/cancel", map[string]string{"hash": "fixture"}, 200, &response)
	if response.State != "cancelled" {
		t.Fatalf("unstarted cancellation did not finish immediately: %q", response.State)
	}
	var list []struct {
		ID, State  string
		HasOutcome *bool `json:"has_outcome"`
		Outcome    map[string]any
	}
	user.call("GET", "runs", nil, 200, &list)
	if len(list) != 3 {
		t.Fatalf("unexpected run list: %+v", list)
	}
	for _, row := range list {
		if row.State != "cancelled" || row.HasOutcome == nil || *row.HasOutcome != (row.ID == confirmed) || row.Outcome != nil {
			t.Fatalf("run summary status or receipt redaction is wrong: %+v", row)
		}
	}

	for _, id := range []string{pending, confirmed, unstarted} {
		j := job{owner: user.owner, kind: "run", target: id, attempt: 5}
		if err := a.db.QueryRow(ctx, `INSERT INTO jobs(owner,kind,target,lease_token,lease_until,attempts)
 VALUES($1,'run',$2,gen_random_uuid(),now()+interval '1 minute',5) RETURNING id,lease_token`, user.owner, id).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, errors.New("synthetic spool I/O failure")); err != nil {
			t.Fatal(err)
		}
	}
	var state, reason string
	var active bool
	if err := a.db.QueryRow(ctx, `SELECT r.state,coalesce(r.outcome->>'error',''),j.active
 FROM runs r JOIN jobs j ON (r.owner,r.id)=(j.owner,j.target)
 WHERE r.owner=$1 AND r.id=$2`, user.owner, pending).Scan(&state, &reason, &active); err != nil {
		t.Fatal(err)
	}
	if state != "uncertain" || !strings.Contains(reason, "did not confirm") || active {
		t.Fatalf("worker did not record terminal uncertainty: state=%q reason=%q active=%v", state, reason, active)
	}
	var stages []string
	if err := a.db.QueryRow(ctx, `SELECT array_agg(stage ORDER BY id) FROM run_events WHERE owner=$1 AND run=$2`,
		user.owner, pending).Scan(&stages); err != nil || strings.Join(stages, ",") != "cancelling,uncertain" {
		t.Fatalf("wrong cancellation events: %v, %v", stages, err)
	}
	var preserved int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM runs WHERE owner=$1 AND state='cancelled'
 AND ((id=$2 AND outcome->>'summary'='Sandbox stop confirmed') OR (id=$3 AND outcome='{}'::jsonb))`,
		user.owner, confirmed, unstarted).Scan(&preserved); err != nil || preserved != 2 {
		t.Fatalf("terminal worker failure overwrote a finished cancellation: count=%d error=%v", preserved, err)
	}
}

func TestCodingTokenHistoryRequiresCompleteOwnerScopedReceipts(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	ctx := t.Context()
	_, err := a.db.Exec(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state,outcome)
 SELECT $1::uuid,'coding.run','{"intent":"review"}'::jsonb,'fixture','observed',
 jsonb_build_object('provider',p.agent,'model','fixture','elapsedMs',75,
 'usage',jsonb_build_object('totalTokens',CASE WHEN p.agent='codex' AND i=1 THEN NULL ELSE i*100 END))
 FROM (VALUES ('codex'),('claude')) p(agent) CROSS JOIN generate_series(1,3) i
 UNION ALL SELECT $2::uuid,'coding.run','{"intent":"review"}'::jsonb,'fixture','observed',
 '{"provider":"claude","model":"fixture","elapsedMs":75,"usage":{"totalTokens":1}}'::jsonb`, user.owner, other.owner)
	if err != nil {
		t.Fatal(err)
	}
	history, err := a.codingHistory(ctx, user.owner, "review")
	if err != nil {
		t.Fatal(err)
	}
	codex, claude := history[[2]string{"codex", "fixture"}], history[[2]string{"claude", "fixture"}]
	if codex.Reliability == nil || codex.TotalTokens != nil || claude.TotalTokens == nil || *claude.TotalTokens != 200 {
		t.Fatalf("unexpected complete or owner-scoped token history: %+v", history)
	}
}

func TestCodingRunSharesMemoryWithAgentsAndHome(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	const repo = "fixture/atlas"
	const base = "1111111111111111111111111111111111111111"
	spool := t.TempDir()
	path := filepath.Join(spool, "status.json")
	t.Setenv("CODING_OWNER_ID", user.owner)
	t.Setenv("CODING_REPOSITORIES", repo)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", path)
	rawRegistry, _ := json.Marshal(codingRegistry{
		UpdatedAt:    time.Now(),
		Repositories: map[string]string{repo: base},
		Providers:    []codingRunnerProvider{{Agent: "claude", Model: "fixture-claude", Intents: []string{"coding", "review"}}},
	})
	if err := atomicFile(path, rawRegistry); err != nil {
		t.Fatal(err)
	}

	var proposal struct{ ID, Hash string }
	user.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": action{
		Repository: repo, Agent: "claude", Intent: "coding", Prompt: "Fix retry backoff in worker",
	}}, 201, &proposal)
	user.call("POST", "runs/"+proposal.ID+"/approve", map[string]string{"hash": proposal.Hash}, 200, nil)
	dir := filepath.Join(spool, proposal.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicFile(filepath.Join(dir, "result.json"), []byte(`{
		"status":"observed",
		"result":{"provider":"claude","model":"fixture-claude","base":"`+base+`","session":"claude-run-1","summary":"Reduced retry delay to 5s and added backoff unit tests.","files":["worker.go"],"commands":[{"command":"go test ./...","exitCode":0}]}
	}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}

	// External Codex session can read the observed Claude coding run via /api/agent-memory.
	var grant struct{ Token string }
	user.call("POST", "agent-grants/codex", nil, 201, &grant)
	req := httptest.NewRequest(http.MethodGet, "/api/agent-memory", nil)
	req.Header.Set("Authorization", "Bearer "+grant.Token)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Reduced retry delay to 5s") || !strings.Contains(rec.Body.String(), "worker.go") {
		t.Fatalf("external agent did not see observed coding run handoff (%d): %s", rec.Code, rec.Body.String())
	}

	// Memory search distinguishes Claude Code from Claude chat exports and surfaces coding handoffs.
	var reply assistantReply
	user.call("POST", "memory/search", map[string]any{"question": "What did Claude Code do on retry backoff?"}, 200, &reply)
	if len(reply.Citations) == 0 || reply.Citations[0].Provider != "claude-code" || !strings.Contains(reply.Citations[0].Body, "Reduced retry delay to 5s") {
		t.Fatalf("memory search did not find claude-code coding run handoff: %+v", reply)
	}

	// Assistant project recap surfaces the recorded coding-agent handoff.
	var recap assistantReply
	user.call("POST", "memory/search", map[string]any{"question": "What did you do for " + repo + "?", "assistant": true}, 200, &recap)
	if len(recap.Items) == 0 || !strings.Contains(recap.Items[0].Detail, "Reduced retry delay to 5s") {
		t.Fatalf("project recap omitted coding-agent handoff: %+v", recap)
	}
}
