package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCodingWorkflowRunsSealedStepsInOrder(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	ctx := t.Context()
	spool := t.TempDir()
	t.Setenv("CODING_OWNER_ID", user.owner)
	t.Setenv("CODING_REPOSITORIES", "fixture/one,fixture/two")
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", filepath.Join(spool, "status.json"))
	const base = "1111111111111111111111111111111111111111"
	registry := codingRegistry{
		UpdatedAt: time.Now(), Repositories: map[string]string{"fixture/one": base, "fixture/two": base},
		Providers: []codingRunnerProvider{{Agent: "codex", Model: "fixture-codex", Intents: []string{"review"}},
			{Agent: "claude", Model: "fixture-claude", Intents: []string{"review"}}},
	}
	raw, _ := json.Marshal(registry)
	if err := atomicFile(filepath.Join(spool, "status.json"), raw); err != nil {
		t.Fatal(err)
	}
	first := workflowStepInput{Tool: "coding.run", Payload: action{Repository: "fixture/one", Agent: "codex", Intent: "review", Prompt: "Check test coverage in the parser", Model: "unapproved"}}
	second := workflowStepInput{Tool: "coding.run", Payload: action{Repository: "fixture/two", Agent: "claude", Intent: "review", Prompt: "Review the documentation examples"}}
	p := workflowInput{Goal: "Review two related codebases", Steps: []workflowStepInput{first, second}}
	other.call("POST", "workflows", p, 403, nil)
	user.call("POST", "workflows", workflowInput{Goal: p.Goal, Steps: []workflowStepInput{first, first}}, 409, nil)
	user.call("POST", "workflows", workflowInput{Goal: p.Goal, Steps: []workflowStepInput{first, {Tool: "file.create"}}}, 400, nil)
	user.call("POST", "workflows", workflowInput{Goal: p.Goal, Steps: []workflowStepInput{first, second, first, second}}, 409, nil)

	type response struct {
		State string
		Steps []struct {
			ID, State string
			Payload   action
		}
	}
	load := func(id, state, firstState, secondState string) response {
		t.Helper()
		var detail response
		user.call("GET", "workflows/"+id, nil, 200, &detail)
		if detail.State != state || len(detail.Steps) != 2 || detail.Steps[0].State != firstState || detail.Steps[1].State != secondState {
			t.Fatalf("unexpected workflow state: %+v", detail)
		}
		return detail
	}
	work := func(id, receipt string) {
		t.Helper()
		if receipt != "" {
			dir := filepath.Join(spool, id)
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := atomicFile(filepath.Join(dir, "result.json"), []byte(receipt)); err != nil {
				t.Fatal(err)
			}
		}
		j := job{owner: user.owner, target: id, kind: "run", attempt: 1}
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, id).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		if err := a.execute(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, nil); err != nil {
			t.Fatal(err)
		}
	}
	create := func() (string, map[string]any) {
		t.Helper()
		var proposal struct {
			ID, Hash string
			Version  int
		}
		user.call("POST", "workflows", p, 201, &proposal)
		return proposal.ID, map[string]any{"hash": proposal.Hash, "version": proposal.Version}
	}
	standalone := func(p action) (string, map[string]string) {
		t.Helper()
		var proposal struct{ ID, Hash string }
		user.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": p}, 201, &proposal)
		return proposal.ID, map[string]string{"hash": proposal.Hash}
	}

	id, approval := create()
	detail := load(id, "awaiting_approval", "approval", "approval")
	if detail.Steps[0].Payload.Base != base || detail.Steps[0].Payload.Model != "fixture-codex" ||
		detail.Steps[1].Payload.Base != base || detail.Steps[1].Payload.Model != "fixture-claude" {
		t.Fatalf("workflow did not seal the reviewed snapshots: %+v", detail.Steps)
	}
	other.call("GET", "workflows/"+id, nil, 404, nil)
	user.call("POST", "workflows/"+id+"/approve", map[string]any{"hash": "wrong", "version": 1}, 409, nil)
	var count int
	if err := a.db.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE owner=$1 AND kind='run'", user.owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("jobs existed before exact approval: count=%d error=%v", count, err)
	}
	user.call("POST", "workflows/"+id+"/approve", approval, 200, nil)
	user.call("POST", "workflows/"+id+"/approve", approval, 409, nil)
	load(id, "running", "queued", "approval")
	duplicateID, duplicateApproval := create()
	user.call("POST", "workflows/"+duplicateID+"/approve", duplicateApproval, 409, nil)
	load(duplicateID, "awaiting_approval", "approval", "approval")
	standaloneID, standaloneApproval := standalone(second.Payload)
	user.call("POST", "runs/"+standaloneID+"/approve", standaloneApproval, 409, nil)
	comparison := second.Payload
	comparison.Agent = "codex"
	comparisonID, comparisonApproval := standalone(comparison)
	user.call("POST", "runs/"+comparisonID+"/approve", comparisonApproval, 200, nil)
	user.call("POST", "runs/"+comparisonID+"/cancel", comparisonApproval, 200, nil)
	work(detail.Steps[0].ID, `{"status":"observed","result":{"summary":"Parser findings","provider":"codex","model":"fixture-codex","base":"`+base+`"}}`)
	load(id, "running", "observed", "queued")
	var deadline time.Time
	if err := a.db.QueryRow(ctx, `UPDATE workflows SET expires_at=now()+interval '10 seconds' WHERE id=$1 RETURNING expires_at`, id).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE runs SET execute_until=$2 WHERE id=$1`, detail.Steps[1].ID, deadline); err != nil {
		t.Fatal(err)
	}
	work(detail.Steps[1].ID, `{"status":"observed","result":{"summary":"Documentation findings","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	requestPath := filepath.Join(spool, detail.Steps[1].ID, "request.json")
	wire, err := os.ReadFile(requestPath)
	var request struct{ Deadline time.Time }
	if err != nil || json.Unmarshal(wire, &request) != nil || !request.Deadline.Equal(deadline) {
		t.Fatalf("the final step exceeded the workflow deadline: %s, want %s (%v)", request.Deadline, deadline, err)
	}
	load(id, "reports_ready", "observed", "observed")
	user.call("POST", "workflows/"+id+"/cancel", approval, 409, nil)
	user.call("POST", "runs/"+standaloneID+"/approve", standaloneApproval, 200, nil)
	user.call("POST", "workflows/"+duplicateID+"/approve", duplicateApproval, 409, nil)
	user.call("POST", "runs/"+standaloneID+"/cancel", standaloneApproval, 200, nil)

	id, approval = create()
	detail = load(id, "awaiting_approval", "approval", "approval")
	user.call("POST", "workflows/"+id+"/approve", approval, 200, nil)
	work(detail.Steps[0].ID, `{"status":"failed","result":{"error":"Fixture failure"}}`)
	load(id, "failed", "failed", "approval")
	user.call("POST", "workflows/"+id+"/retry", approval, 409, nil)
	if err := a.db.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE owner=$1 AND target=$2", user.owner, detail.Steps[1].ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed predecessor released a dependent run: count=%d error=%v", count, err)
	}
	user.call("POST", "workflows/"+id+"/cancel", approval, 200, nil)
	load(id, "cancelled", "failed", "cancelled")

	id, approval = create()
	detail = load(id, "awaiting_approval", "approval", "approval")
	user.call("POST", "workflows/"+id+"/approve", approval, 200, nil)
	work(detail.Steps[0].ID, `{"status":"observed","result":{"summary":"Wrong provider","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	load(id, "waiting", "uncertain", "approval")
	requestPath = filepath.Join(spool, detail.Steps[0].ID, "request.json")
	if err := os.Remove(requestPath); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "workflows/"+id+"/reconcile", approval, 200, nil)
	work(detail.Steps[0].ID, `{"status":"observed","result":{"summary":"Reconciled findings","provider":"codex","model":"fixture-codex","base":"`+base+`"}}`)
	load(id, "running", "observed", "queued")
	if _, err := os.Stat(requestPath); !os.IsNotExist(err) {
		t.Fatalf("the receipt check dispatched a new request: %v", err)
	}

	// Simulate cancellation after the worker records a start, before spool dispatch.
	if _, err := a.db.Exec(ctx, `UPDATE runs SET state='executing',started_at=now() WHERE id=$1`, detail.Steps[1].ID); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "workflows/"+id+"/cancel", approval, 200, nil)
	load(id, "cancelling", "observed", "cancelled")
	work(detail.Steps[1].ID, "")
	load(id, "cancelled", "observed", "cancelled")
	if _, err := os.Stat(filepath.Join(spool, detail.Steps[1].ID, "request.json")); !os.IsNotExist(err) {
		t.Fatalf("the cancelled job dispatched a runner request: %v", err)
	}
}
