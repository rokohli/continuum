package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupCodingDAGFixture(t *testing.T, a *app, owner string, repos ...string) (string, string) {
	t.Helper()
	spool := t.TempDir()
	const base = "1111111111111111111111111111111111111111"
	repoCommits := make(map[string]string, len(repos))
	for _, repo := range repos {
		repoCommits[repo] = base
	}
	t.Setenv("CODING_OWNER_ID", owner)
	t.Setenv("CODING_REPOSITORIES", strings.Join(repos, ","))
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", filepath.Join(spool, "status.json"))
	raw, _ := json.Marshal(codingRegistry{
		UpdatedAt:    time.Now(),
		Repositories: repoCommits,
		Providers: []codingRunnerProvider{
			{Agent: "codex", Model: "fixture-codex", Intents: []string{"coding", "review"}},
			{Agent: "claude", Model: "fixture-claude", Intents: []string{"coding", "review"}},
		},
	})
	if err := atomicFile(filepath.Join(spool, "status.json"), raw); err != nil {
		t.Fatal(err)
	}
	return spool, base
}

func TestCodingDAGValidationAndCycleRejection(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	setupCodingDAGFixture(t, a, user.owner, "fixture/one", "fixture/two", "fixture/three")

	s1 := workflowStepInput{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/one", Agent: "codex", Intent: "review", Prompt: "Audit step one"}}
	s2 := workflowStepInput{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/two", Agent: "claude", Intent: "review", Prompt: "Audit step two"}}
	s3 := workflowStepInput{Tool: "coding.run", DependsOn: []int{1, 2}, Payload: action{Repository: "fixture/three", Agent: "codex", Intent: "review", Prompt: "Synthesize findings"}}

	// Non-coding workflow cannot supply dependsOn.
	user.call("POST", "workflows", workflowInput{
		Goal:  "Non-coding DAG rejected",
		Steps: []workflowStepInput{{Tool: "email.draft", DependsOn: []int{}, Payload: action{To: "a@example.test", Subject: "Hi", Body: "Test"}}},
	}, 400, nil)

	// Out-of-range dependency rejected.
	badRange := s2
	badRange.DependsOn = []int{3}
	user.call("POST", "workflows", workflowInput{Goal: "Bad range", Steps: []workflowStepInput{s1, badRange}}, 400, nil)

	badZero := s2
	badZero.DependsOn = []int{0}
	user.call("POST", "workflows", workflowInput{Goal: "Zero dep", Steps: []workflowStepInput{s1, badZero}}, 400, nil)

	// Self-dependency rejected as cycle.
	selfDep := s1
	selfDep.DependsOn = []int{1}
	user.call("POST", "workflows", workflowInput{Goal: "Self cycle", Steps: []workflowStepInput{selfDep, s2}}, 409, nil)

	// 2-node cycle rejected.
	c1, c2 := s1, s2
	c1.DependsOn = []int{2}
	c2.DependsOn = []int{1}
	user.call("POST", "workflows", workflowInput{Goal: "Two node cycle", Steps: []workflowStepInput{c1, c2}}, 409, nil)

	// 3-node cycle rejected.
	c3 := s3
	c1.DependsOn = []int{3}
	c2.DependsOn = []int{1}
	c3.DependsOn = []int{2}
	user.call("POST", "workflows", workflowInput{Goal: "Three node cycle", Steps: []workflowStepInput{c1, c2, c3}}, 409, nil)

	// Reverse-numbered acyclic DAG (step 1 depends on step 2) is allowed.
	rev1 := s1
	rev1.DependsOn = []int{2}
	var revResp struct {
		ID, Hash string
		Version  int
	}
	user.call("POST", "workflows", workflowInput{Goal: "Reverse acyclic DAG", Steps: []workflowStepInput{rev1, s2}}, 201, &revResp)

	// Tampering depends_on in DB invalidates workflow plan hash on approval.
	var valid struct {
		ID, Hash string
		Version  int
	}
	user.call("POST", "workflows", workflowInput{Goal: "Tamper check", Steps: []workflowStepInput{s1, s2, s3}}, 201, &valid)
	if _, err := a.db.Exec(t.Context(), `UPDATE runs SET depends_on='{1}' WHERE owner=$1 AND workflow=$2 AND workflow_step=3`, user.owner, valid.ID); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "workflows/"+valid.ID+"/approve", map[string]any{"hash": valid.Hash, "version": valid.Version}, 409, nil)
}

func TestCodingDAGParallelSchedulingAndCancellationPropagation(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	spool, base := setupCodingDAGFixture(t, a, user.owner, "fixture/one", "fixture/two", "fixture/three", "fixture/four")

	workStep := func(runID, receipt string) {
		t.Helper()
		if receipt != "" {
			dir := filepath.Join(spool, runID)
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := atomicFile(filepath.Join(dir, "result.json"), []byte(receipt)); err != nil {
				t.Fatal(err)
			}
		}
		j := job{owner: user.owner, target: runID, kind: "run", attempt: 1}
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, runID).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		if err := a.execute(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, nil); err != nil {
			t.Fatal(err)
		}
	}

	type wfDetail struct {
		State string
		DAG   bool
		Steps []struct {
			ID           string
			State        string
			WorkflowStep int    `json:"workflow_step"`
			DependsOn    []int  `json:"depends_on"`
			Outcome      map[string]any
		}
	}
	load := func(id, wantState string, wantStepStates ...string) wfDetail {
		t.Helper()
		var detail wfDetail
		user.call("GET", "workflows/"+id, nil, 200, &detail)
		if detail.State != wantState || !detail.DAG || len(detail.Steps) != len(wantStepStates) {
			t.Fatalf("unexpected workflow %s state=%q dag=%v steps=%+v", id, detail.State, detail.DAG, detail.Steps)
		}
		for i, want := range wantStepStates {
			if detail.Steps[i].State != want {
				t.Fatalf("step %d state=%q, want %q (detail=%+v)", i+1, detail.Steps[i].State, want, detail)
			}
		}
		return detail
	}

	// 1. Diamond DAG: Steps 1 & 2 run concurrently; Step 3 waits for both; Step 4 waits for Step 3.
	cfg := defaults()
	cfg.CodingMinutes = 5
	user.call("PATCH", "settings", cfg, 200, nil)
	steps := []workflowStepInput{
		{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/one", Agent: "codex", Intent: "review", Prompt: "Check parser"}},
		{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/two", Agent: "claude", Intent: "review", Prompt: "Check docs"}},
		{Tool: "coding.run", DependsOn: []int{1, 2}, Payload: action{Repository: "fixture/three", Agent: "codex", Intent: "review", Prompt: "Integrate findings"}},
		{Tool: "coding.run", DependsOn: []int{3}, Payload: action{Repository: "fixture/four", Agent: "claude", Intent: "review", Prompt: "Final check"}},
	}
	var prop struct {
		ID, Hash string
		Version  int
	}
	user.call("POST", "workflows", workflowInput{Goal: "Diamond DAG", Steps: steps}, 201, &prop)
	approval := map[string]any{"hash": prop.Hash, "version": prop.Version}
	user.call("POST", "workflows/"+prop.ID+"/approve", approval, 200, nil)
	d := load(prop.ID, "running", "queued", "queued", "approval", "approval")

	// Verify Step 3 is NOT permitted before its prerequisites finish.
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	allowedStep3, err := workflowRunPermission(ctx, tx, runRecord{ID: d.Steps[2].ID, Owner: user.owner, Workflow: prop.ID}, false)
	_ = tx.Rollback(ctx)
	if err != nil || allowedStep3 {
		t.Fatalf("dependent step 3 should be blocked until upstream steps complete: allowed=%v err=%v", allowedStep3, err)
	}

	// Execute Step 1 & Step 2 concurrently via worker goroutines.
	for i, spec := range []struct {
		id, agent, model, summary string
	}{
		{d.Steps[0].ID, "codex", "fixture-codex", "Parser ok"},
		{d.Steps[1].ID, "claude", "fixture-claude", "Docs ok"},
	} {
		dir := filepath.Join(spool, spec.id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		receipt, _ := json.Marshal(map[string]any{
			"status": "observed",
			"result": map[string]any{"summary": spec.summary, "provider": spec.agent, "model": spec.model, "base": base},
		})
		if err := atomicFile(filepath.Join(dir, "result.json"), receipt); err != nil {
			t.Fatal(err)
		}
		_ = i
	}
	var wg sync.WaitGroup
	for _, stepID := range []string{d.Steps[0].ID, d.Steps[1].ID} {
		wg.Go(func() {
			j := job{owner: user.owner, target: stepID, kind: "run", attempt: 1}
			if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, stepID).Scan(&j.id, &j.lease); err != nil {
				t.Error(err)
				return
			}
			if err := a.execute(ctx, j); err != nil {
				t.Error(err)
				return
			}
			if err := a.finishJob(ctx, j, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		t.Fatal("concurrent root execution failed")
	}

	// Both roots observed -> Step 3 queued, Step 4 still in approval.
	load(prop.ID, "running", "observed", "observed", "queued", "approval")
	workStep(d.Steps[2].ID, `{"status":"observed","result":{"summary":"Integrated","provider":"codex","model":"fixture-codex","base":"`+base+`"}}`)
	load(prop.ID, "running", "observed", "observed", "observed", "queued")
	workStep(d.Steps[3].ID, `{"status":"observed","result":{"summary":"Final verified","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	load(prop.ID, "reports_ready", "observed", "observed", "observed", "observed")

	// 2. Failure propagation: Step 1 fails while sibling Step 2 runs; Step 3 & Step 4 (descendants of 1) cancel automatically, Step 2 finishes observed -> partially_completed.
	var failProp struct {
		ID, Hash string
		Version  int
	}
	user.call("POST", "workflows", workflowInput{Goal: "DAG failure propagation", Steps: steps}, 201, &failProp)
	user.call("POST", "workflows/"+failProp.ID+"/approve", map[string]any{"hash": failProp.Hash, "version": failProp.Version}, 200, nil)
	fd := load(failProp.ID, "running", "queued", "queued", "approval", "approval")

	workStep(fd.Steps[0].ID, `{"status":"failed","result":{"error":"Step 1 failed"}}`)
	fdAfterFail := load(failProp.ID, "running", "failed", "queued", "cancelled", "cancelled")
	if got, _ := fdAfterFail.Steps[2].Outcome["blockedByStep"].(float64); got != 1 {
		t.Fatalf("expected step 3 blockedByStep=1, got %+v", fdAfterFail.Steps[2].Outcome)
	}
	// Step 2 continues to completion independently.
	workStep(fd.Steps[1].ID, `{"status":"observed","result":{"summary":"Independent branch succeeded","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	load(failProp.ID, "partially_completed", "failed", "observed", "cancelled", "cancelled")

	// 3. Reconcile finds an uncertain sibling even when another branch failed.
	var recProp struct {
		ID, Hash string
		Version  int
	}
	recApproval := map[string]any{}
	user.call("POST", "workflows", workflowInput{Goal: "DAG reconcile with failed sibling", Steps: steps[:3]}, 201, &recProp)
	recApproval = map[string]any{"hash": recProp.Hash, "version": recProp.Version}
	user.call("POST", "workflows/"+recProp.ID+"/approve", recApproval, 200, nil)
	rd := load(recProp.ID, "running", "queued", "queued", "approval")
	workStep(rd.Steps[0].ID, `{"status":"failed","result":{"error":"Step 1 failed"}}`)
	workStep(rd.Steps[1].ID, `{"status":"observed","result":{"summary":"Wrong model","provider":"codex","model":"fixture-codex","base":"`+base+`"}}`)
	load(recProp.ID, "waiting", "failed", "uncertain", "cancelled")
	_ = os.Remove(filepath.Join(spool, rd.Steps[1].ID, "request.json"))
	user.call("POST", "workflows/"+recProp.ID+"/reconcile", recApproval, 200, nil)
	workStep(rd.Steps[1].ID, `{"status":"observed","result":{"summary":"Reconciled sibling","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	load(recProp.ID, "partially_completed", "failed", "observed", "cancelled")

	// 4. Cancellation of active parallel children stops both running children cleanly.
	var cancelProp struct {
		ID, Hash string
		Version  int
	}
	user.call("POST", "workflows", workflowInput{Goal: "Cancel active DAG children", Steps: steps[:3]}, 201, &cancelProp)
	cancelApproval := map[string]any{"hash": cancelProp.Hash, "version": cancelProp.Version}
	user.call("POST", "workflows/"+cancelProp.ID+"/approve", cancelApproval, 200, nil)
	cd := load(cancelProp.ID, "running", "queued", "queued", "approval")

	// Start both root jobs so both pollCodingSpool loops are executing concurrently.
	childCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()
	var childWG sync.WaitGroup
	for _, stepID := range []string{cd.Steps[0].ID, cd.Steps[1].ID} {
		childWG.Go(func() {
			j := job{owner: user.owner, target: stepID, kind: "run", attempt: 1}
			if err := a.db.QueryRow(childCtx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, stepID).Scan(&j.id, &j.lease); err != nil {
				t.Error(err)
				return
			}
			if err := a.execute(childCtx, j); err != nil {
				t.Error(err)
				return
			}
			if err := a.finishJob(childCtx, j, nil); err != nil {
				t.Error(err)
			}
		})
	}
	// Wait until both spool request.json files exist.
	for _, stepID := range []string{cd.Steps[0].ID, cd.Steps[1].ID} {
		reqPath := filepath.Join(spool, stepID, "request.json")
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(reqPath); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, err := os.Stat(reqPath); err != nil {
			t.Fatalf("expected request.json for %s: %v", stepID, err)
		}
	}
	user.call("POST", "workflows/"+cancelProp.ID+"/cancel", cancelApproval, 200, nil)
	load(cancelProp.ID, "cancelling", "cancelled", "cancelled", "cancelled")

	// Both active children must receive cancel files and report stopped receipts.
	for _, stepID := range []string{cd.Steps[0].ID, cd.Steps[1].ID} {
		cancelPath := filepath.Join(spool, stepID, "cancel")
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(cancelPath); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, err := os.Stat(cancelPath); err != nil {
			t.Fatalf("expected cancel sentinel for active child %s: %v", stepID, err)
		}
		if err := atomicFile(filepath.Join(spool, stepID, "result.json"), []byte(`{"status":"cancelled","result":{"summary":"Sandbox stop confirmed"}}`)); err != nil {
			t.Fatal(err)
		}
	}
	childWG.Wait()
	load(cancelProp.ID, "cancelled", "cancelled", "cancelled", "cancelled")

	// 5. Full approval policy auto-queues all DAG root steps.
	cfg.ApprovalPolicy = "full"
	user.call("PATCH", "settings", cfg, 200, nil)
	var autoProp struct {
		ID           string
		State        string
		AutoApproved bool `json:"autoApproved"`
	}
	user.call("POST", "workflows", workflowInput{Goal: "Full policy DAG", Steps: steps[:3]}, 201, &autoProp)
	if !autoProp.AutoApproved || autoProp.State != "running" {
		t.Fatalf("expected auto-approved running DAG, got %+v", autoProp)
	}
	load(autoProp.ID, "running", "queued", "queued", "approval")
}

func TestCodingApplyOverlapProtection(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	spool, base := setupCodingDAGFixture(t, a, user.owner, "fixture/one", "fixture/two")

	const patch1 = "diff --git a/baseline/a.go b/workspace/a.go\n--- a/baseline/a.go\n+++ b/workspace/a.go\n@@ -1 +1 @@\n-const a = 1\n+const a = 2\n"
	const patch2 = "diff --git a/baseline/b.go b/workspace/b.go\n--- a/baseline/b.go\n+++ b/workspace/b.go\n@@ -1 +1 @@\n-const b = 1\n+const b = 2\n"

	seedObservedRun := func(repo, patch, file string) string {
		t.Helper()
		var run struct{ ID, Hash string }
		user.call("POST", "runs", map[string]any{
			"tool":    "coding.run",
			"payload": action{Repository: repo, Agent: "codex", Intent: "coding", Base: base, Prompt: "Change " + file},
		}, 201, &run)
		user.call("POST", "runs/"+run.ID+"/approve", map[string]string{"hash": run.Hash}, 200, nil)
		if err := os.MkdirAll(filepath.Join(spool, run.ID), 0700); err != nil {
			t.Fatal(err)
		}
		rec, _ := json.Marshal(map[string]any{
			"status": "observed",
			"result": map[string]any{
				"provider": "codex", "model": "fixture-codex", "base": base,
				"summary": "Changed " + file, "files": []string{file}, "diff": patch,
				"artifact": map[string]any{
					"kind": "patch", "runId": run.ID, "repository": repo, "base": base,
					"status": "ready", "digest": digest([]byte(patch)), "bytes": len(patch), "files": []string{file},
				},
			},
		})
		if err := atomicFile(filepath.Join(spool, run.ID, "result.json"), rec); err != nil {
			t.Fatal(err)
		}
		j := job{owner: user.owner, target: run.ID, kind: "run", attempt: 1}
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, run.ID).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		if err := a.execute(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, nil); err != nil {
			t.Fatal(err)
		}
		return run.ID
	}

	src1 := seedObservedRun("fixture/one", patch1, "a.go")
	src2 := seedObservedRun("fixture/one", patch2, "b.go")
	srcOther := seedObservedRun("fixture/two", patch1, "a.go")

	var apply1, apply2, applyOther struct{ ID, Hash string }
	user.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": src1, "payload": action{}}, 201, &apply1)
	user.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": src2, "payload": action{}}, 201, &apply2)
	user.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": srcOther, "payload": action{}}, 201, &applyOther)

	// Approve apply1 -> active queued; apply2 on same repository blocked with 409; applyOther on separate repo allowed.
	user.call("POST", "runs/"+apply1.ID+"/approve", map[string]string{"hash": apply1.Hash}, 200, nil)
	user.call("POST", "runs/"+apply2.ID+"/approve", map[string]string{"hash": apply2.Hash}, 409, nil)
	user.call("POST", "runs/"+applyOther.ID+"/approve", map[string]string{"hash": applyOther.Hash}, 200, nil)

	// Even if apply1 becomes uncertain, apply2 on same repo stays blocked.
	if _, err := a.db.Exec(ctx, `UPDATE runs SET state='uncertain' WHERE owner=$1 AND id=$2`, user.owner, apply1.ID); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "runs/"+apply2.ID+"/approve", map[string]string{"hash": apply2.Hash}, 409, nil)

	// Dispatch overlap guard refuses to spool apply2 while apply1 has an active spooled request.
	if _, err := a.db.Exec(ctx, `UPDATE runs SET state='executing',started_at=now() WHERE owner=$1 AND id=$2`, user.owner, apply1.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(spool, apply1.ID), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicFile(filepath.Join(spool, apply1.ID, "request.json"), []byte(`{"id":"`+apply1.ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE runs SET state='executing',started_at=now() WHERE owner=$1 AND id=$2`, user.owner, apply2.ID); err != nil {
		t.Fatal(err)
	}
	var j2 job
	if err := a.db.QueryRow(ctx, `INSERT INTO jobs(owner,kind,target,lease_token,lease_until)
 VALUES($1,'run',$2,gen_random_uuid(),now()+interval '1 minute') RETURNING id,lease_token`, user.owner, apply2.ID).Scan(&j2.id, &j2.lease); err != nil {
		t.Fatal(err)
	}
	j2.owner, j2.kind, j2.target, j2.attempt = user.owner, "run", apply2.ID, 1
	var p2 action
	if err := a.db.QueryRow(ctx, `SELECT payload FROM runs WHERE id=$1`, apply2.ID).Scan(&p2); err != nil {
		t.Fatal(err)
	}
	res, state, err := a.executeCodingApply(ctx, j2, runRecord{ID: apply2.ID, Owner: user.owner, Tool: "coding.apply", State: "executing", Payload: p2})
	if err != nil || state != "failed" {
		t.Fatalf("expected executeCodingApply overlap to fail closed, got state=%q err=%v res=%+v", state, err, res)
	}
	if _, statErr := os.Stat(filepath.Join(spool, apply2.ID, "request.json")); !os.IsNotExist(statErr) {
		t.Fatalf("overlapping apply wrote request.json: %v", statErr)
	}
}

func TestCodingDAGReconcileSkipsExhaustedSteps(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	spool, base := setupCodingDAGFixture(t, a, user.owner, "fixture/one", "fixture/two", "fixture/three")

	type workflowView struct {
		State string
		Steps []struct {
			ID, State       string
			WorkflowRetries int `json:"workflow_retries"`
		}
	}
	load := func(id, state string, wantStates ...string) workflowView {
		t.Helper()
		var detail workflowView
		user.call("GET", "workflows/"+id, nil, 200, &detail)
		if detail.State != state || len(detail.Steps) != len(wantStates) {
			t.Fatalf("unexpected workflow state %q (want %q): %+v", detail.State, state, detail)
		}
		for i, want := range wantStates {
			if detail.Steps[i].State != want {
				t.Fatalf("step %d state=%q want=%q (detail=%+v)", i+1, detail.Steps[i].State, want, detail)
			}
		}
		return detail
	}
	workStep := func(stepID, receipt string) {
		t.Helper()
		if receipt != "" {
			dir := filepath.Join(spool, stepID)
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := atomicFile(filepath.Join(dir, "result.json"), []byte(receipt)); err != nil {
				t.Fatal(err)
			}
		}
		j := job{owner: user.owner, target: stepID, kind: "run", attempt: 1}
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, stepID).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		if err := a.execute(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, nil); err != nil {
			t.Fatal(err)
		}
	}

	steps := []workflowStepInput{
		{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/one", Agent: "codex", Intent: "review", Prompt: "Check parser"}},
		{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/two", Agent: "claude", Intent: "review", Prompt: "Check docs"}},
		{Tool: "coding.run", DependsOn: []int{2}, Payload: action{Repository: "fixture/three", Agent: "codex", Intent: "review", Prompt: "Follow-up docs"}},
	}
	var prop struct {
		ID, Hash string
		Version  int
	}
	user.call("POST", "workflows", workflowInput{Goal: "Parallel reconcile DAG", Steps: steps}, 201, &prop)
	approval := map[string]any{"hash": prop.Hash, "version": prop.Version}
	user.call("POST", "workflows/"+prop.ID+"/approve", approval, 200, nil)
	d := load(prop.ID, "running", "queued", "queued", "approval")

	// Both parallel root steps end up uncertain.
	workStep(d.Steps[0].ID, `{"status":"observed","result":{"summary":"Wrong provider","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	workStep(d.Steps[1].ID, `{"status":"observed","result":{"summary":"Wrong provider","provider":"codex","model":"fixture-codex","base":"`+base+`"}}`)
	load(prop.ID, "waiting", "uncertain", "uncertain", "approval")

	// Step 1 uses both of its recovery checks and stays uncertain.
	for i := 0; i < 2; i++ {
		_ = os.Remove(filepath.Join(spool, d.Steps[0].ID, "request.json"))
		user.call("POST", "workflows/"+prop.ID+"/reconcile", approval, 200, nil)
		workStep(d.Steps[0].ID, `{"status":"observed","result":{"summary":"Still mismatched","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	}
	afterExhausted := load(prop.ID, "waiting", "uncertain", "uncertain", "approval")
	if afterExhausted.Steps[0].WorkflowRetries != 2 || afterExhausted.Steps[1].WorkflowRetries != 0 {
		t.Fatalf("unexpected retry counts after exhausting step 1: %+v", afterExhausted.Steps)
	}

	// Explicit targeting of exhausted step 1 is rejected.
	user.call("POST", "workflows/"+prop.ID+"/reconcile", map[string]any{"hash": prop.Hash, "version": prop.Version, "step": 1}, 409, nil)

	// Default reconcile skips exhausted step 1, checks step 2, and releases step 3.
	_ = os.Remove(filepath.Join(spool, d.Steps[1].ID, "request.json"))
	user.call("POST", "workflows/"+prop.ID+"/reconcile", approval, 200, nil)
	workStep(d.Steps[1].ID, `{"status":"observed","result":{"summary":"Docs ok","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	afterStep2 := load(prop.ID, "waiting", "uncertain", "observed", "queued")
	if afterStep2.Steps[1].WorkflowRetries != 1 {
		t.Fatalf("expected step 2 workflow_retries=1, got %+v", afterStep2.Steps)
	}
	workStep(d.Steps[2].ID, `{"status":"observed","result":{"summary":"Follow-up ok","provider":"codex","model":"fixture-codex","base":"`+base+`"}}`)
	load(prop.ID, "waiting", "uncertain", "observed", "observed")

	// Negative or out-of-range step parameter is rejected with 400, and step targeting on cancel is rejected with 400.
	user.call("POST", "workflows/"+prop.ID+"/reconcile", map[string]any{"hash": prop.Hash, "version": prop.Version, "step": -1}, 400, nil)
	user.call("POST", "workflows/"+prop.ID+"/reconcile", map[string]any{"hash": prop.Hash, "version": prop.Version, "step": 99}, 400, nil)
	user.call("POST", "workflows/"+prop.ID+"/cancel", map[string]any{"hash": prop.Hash, "version": prop.Version, "step": 1}, 400, nil)

	// Cancelling a workflow whose remaining uncertain step has exhausted recovery (and cannot be checked after cancel)
	// transitions out of waiting to cancelled instead of wedging in waiting.
	user.call("POST", "workflows/"+prop.ID+"/cancel", approval, 200, nil)
	load(prop.ID, "cancelled", "uncertain", "observed", "observed")
}

func TestWorkflowStatusCancelledWithUncertainRecovery(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	spool, base := setupCodingDAGFixture(t, a, user.owner, "fixture/one", "fixture/two")

	// 1. Explicit step targeting reconciles Step 2 even when Step 1 is also uncertain and checkable.
	steps := []workflowStepInput{
		{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/one", Agent: "codex", Intent: "review", Prompt: "Check parser"}},
		{Tool: "coding.run", DependsOn: []int{}, Payload: action{Repository: "fixture/two", Agent: "claude", Intent: "review", Prompt: "Check docs"}},
	}
	var prop struct {
		ID, Hash string
		Version  int
	}
	user.call("POST", "workflows", workflowInput{Goal: "Explicit step reconcile", Steps: steps}, 201, &prop)
	approval := map[string]any{"hash": prop.Hash, "version": prop.Version}
	user.call("POST", "workflows/"+prop.ID+"/approve", approval, 200, nil)
	var detail struct {
		State string
		Steps []struct {
			ID, State       string
			WorkflowRetries int `json:"workflow_retries"`
		}
	}
	user.call("GET", "workflows/"+prop.ID, nil, 200, &detail)
	workStep := func(stepID, receipt string) {
		t.Helper()
		dir := filepath.Join(spool, stepID)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := atomicFile(filepath.Join(dir, "result.json"), []byte(receipt)); err != nil {
			t.Fatal(err)
		}
		j := job{owner: user.owner, target: stepID, kind: "run", attempt: 1}
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, stepID).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		if err := a.execute(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, nil); err != nil {
			t.Fatal(err)
		}
	}
	workStep(detail.Steps[0].ID, `{"status":"observed","result":{"summary":"Wrong provider","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	workStep(detail.Steps[1].ID, `{"status":"observed","result":{"summary":"Wrong provider","provider":"codex","model":"fixture-codex","base":"`+base+`"}}`)

	// Explicitly reconcile Step 2 while Step 1 is still uncertain with 0 retries.
	_ = os.Remove(filepath.Join(spool, detail.Steps[1].ID, "request.json"))
	user.call("POST", "workflows/"+prop.ID+"/reconcile", map[string]any{"hash": prop.Hash, "version": prop.Version, "step": 2}, 200, nil)
	workStep(detail.Steps[1].ID, `{"status":"observed","result":{"summary":"Step 2 ok","provider":"claude","model":"fixture-claude","base":"`+base+`"}}`)
	user.call("GET", "workflows/"+prop.ID, nil, 200, &detail)
	if detail.State != "waiting" || detail.Steps[0].State != "uncertain" || detail.Steps[0].WorkflowRetries != 0 ||
		detail.Steps[1].State != "observed" || detail.Steps[1].WorkflowRetries != 1 {
		t.Fatalf("unexpected state after explicit step 2 reconcile: %+v", detail)
	}

	// Cancelling the coding workflow with an unexhausted uncertain step (!can_check_after_cancel) transitions out of waiting to cancelled.
	user.call("POST", "workflows/"+prop.ID+"/cancel", approval, 200, nil)
	user.call("GET", "workflows/"+prop.ID, nil, 200, &detail)
	if detail.State != "cancelled" {
		t.Fatalf("expected cancelled state when coding uncertain step cannot be checked after cancel, got %q", detail.State)
	}

	// 2. Cancelled provider workflow stays waiting while can_check_after_cancel && workflow_retries < 2,
	//    and transitions to cancelled once recovery checks are exhausted (workflow_retries = 2).
	credential, _ := json.Marshal(token{Access: "fixture"})
	cfg, _ := json.Marshal(connectionConfig{Selected: []string{"primary"}})
	var connID string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,credential,scopes,account,config)
 VALUES($1,'calendar',$2,$3,'owner@example.test',$4) RETURNING id`, user.owner, a.seal(credential, user.owner+":calendar"), calendarWrite, cfg).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	calPayload, _ := json.Marshal(action{Title: "Review", Calendar: "primary"})
	calHash := digest(calPayload)
	var calWFID string
	if err := a.db.QueryRow(ctx, `INSERT INTO workflows(owner,goal,plan_hash,approved_hash,approved_at,cancelled_at,step_count)
 VALUES($1,'Cancel calendar recovery exhaustion',$2,$2,now(),now(),1) RETURNING id`, user.owner, calHash).Scan(&calWFID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO runs(owner,workflow,workflow_step,connection,tool,payload,payload_hash,state,reviewed_account,workflow_retries,approved_at)
 VALUES($1,$2,1,$3,'calendar.create',$4,$5,'uncertain','owner@example.test',1,now())`,
		user.owner, calWFID, connID, calPayload, calHash); err != nil {
		t.Fatal(err)
	}
	user.call("GET", "workflows/"+calWFID, nil, 200, &detail)
	if detail.State != "waiting" {
		t.Fatalf("expected waiting with 1 retry remaining after cancel, got %q", detail.State)
	}
	// Disconnecting the provider connection while cancelled transitions out of waiting to cancelled instead of wedging.
	if _, err := a.db.Exec(ctx, `UPDATE connections SET status='disconnected' WHERE owner=$1 AND id=$2`, user.owner, connID); err != nil {
		t.Fatal(err)
	}
	user.call("GET", "workflows/"+calWFID, nil, 200, &detail)
	if detail.State != "cancelled" {
		t.Fatalf("expected cancelled when provider connection is disconnected after cancel, got %q", detail.State)
	}
	if _, err := a.db.Exec(ctx, `UPDATE connections SET status='connected' WHERE owner=$1 AND id=$2`, user.owner, connID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE runs SET workflow_retries=2 WHERE owner=$1 AND workflow=$2`, user.owner, calWFID); err != nil {
		t.Fatal(err)
	}
	user.call("GET", "workflows/"+calWFID, nil, 200, &detail)
	if detail.State != "cancelled" {
		t.Fatalf("expected cancelled once workflow_retries=2 after cancel, got %q", detail.State)
	}
}

func TestCodingApplyReceiptReconciliation(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	ctx := t.Context()
	spool, base := setupCodingDAGFixture(t, a, user.owner, "fixture/one")

	seedApply := func(fileName, line string) (string, string, string, int) {
		t.Helper()
		patch := "diff --git a/baseline/" + fileName + " b/workspace/" + fileName + "\n--- a/baseline/" + fileName + "\n+++ b/workspace/" + fileName + "\n@@ -0,0 +1 @@\n+" + line + "\n"
		patchDigest := digest([]byte(patch))
		var src struct{ ID, Hash string }
		user.call("POST", "runs", map[string]any{
			"tool":    "coding.run",
			"payload": action{Repository: "fixture/one", Agent: "codex", Intent: "coding", Prompt: "Create " + fileName},
		}, 201, &src)
		user.call("POST", "runs/"+src.ID+"/approve", map[string]string{"hash": src.Hash}, 200, nil)
		receipt, _ := json.Marshal(map[string]any{
			"status": "observed",
			"result": map[string]any{
				"summary": "Created " + fileName, "provider": "codex", "model": "fixture-codex", "base": base,
				"files": []string{fileName}, "diff": patch,
				"artifact": map[string]any{
					"kind": "patch", "runId": src.ID, "repository": "fixture/one", "base": base,
					"status": "ready", "digest": patchDigest, "bytes": len(patch), "files": []string{fileName},
				},
			},
		})
		if err := os.MkdirAll(filepath.Join(spool, src.ID), 0700); err != nil {
			t.Fatal(err)
		}
		if err := atomicFile(filepath.Join(spool, src.ID, "result.json"), receipt); err != nil {
			t.Fatal(err)
		}
		var j job
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, src.ID).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		j.owner, j.kind, j.target, j.attempt = user.owner, "run", src.ID, 1
		if err := a.execute(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, nil); err != nil {
			t.Fatal(err)
		}
		var apply struct{ ID, Hash string }
		user.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": src.ID, "payload": action{}}, 201, &apply)
		return apply.ID, apply.Hash, patchDigest, len(patch)
	}

	workApply := func(runID string) {
		t.Helper()
		var j job
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, runID).Scan(&j.id, &j.lease); err != nil {
			t.Fatal(err)
		}
		j.owner, j.kind, j.target, j.attempt = user.owner, "run", runID, 1
		if err := a.execute(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := a.finishJob(ctx, j, nil); err != nil {
			t.Fatal(err)
		}
	}

	apply1ID, apply1Hash, patch1Digest, patch1Bytes := seedApply("a.go", "package a")
	apply2ID, apply2Hash, _, _ := seedApply("b.go", "package b")
	user.call("POST", "runs/"+apply1ID+"/approve", map[string]string{"hash": apply1Hash}, 200, nil)
	if _, err := a.db.Exec(ctx, `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE owner=$1 AND kind='run' AND target=$2`, user.owner, apply1ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE runs SET state='uncertain',started_at=now(),outcome='{"error":"Runner timed out"}'::jsonb WHERE owner=$1 AND id=$2`, user.owner, apply1ID); err != nil {
		t.Fatal(err)
	}

	// Uncertain coding.apply exposes can_reconcile and blocks overlapping apply2.
	var detail struct {
		State        string
		CanReconcile bool `json:"can_reconcile"`
		Outcome      map[string]any
	}
	user.call("GET", "runs/"+apply1ID, nil, 200, &detail)
	if detail.State != "uncertain" || !detail.CanReconcile {
		t.Fatalf("expected uncertain coding.apply with can_reconcile=true, got %+v", detail)
	}
	user.call("POST", "runs/"+apply2ID+"/approve", map[string]string{"hash": apply2Hash}, 409, nil)
	other.call("POST", "runs/"+apply1ID+"/reconcile", map[string]string{"hash": apply1Hash}, 404, nil)
	user.call("POST", "runs/"+apply1ID+"/reconcile", map[string]string{"hash": strings.Repeat("0", 64)}, 409, nil)

	// First check without a receipt on disk stays uncertain (and does not dispatch a new request).
	user.call("POST", "runs/"+apply1ID+"/reconcile", map[string]string{"hash": apply1Hash}, 200, nil)
	workApply(apply1ID)
	if _, err := os.Stat(filepath.Join(spool, apply1ID, "request.json")); !os.IsNotExist(err) {
		t.Fatalf("reconcile unexpectedly wrote a new request.json: %v", err)
	}
	user.call("GET", "runs/"+apply1ID, nil, 200, &detail)
	if detail.State != "uncertain" || !detail.CanReconcile {
		t.Fatalf("expected uncertain with 1 retry remaining, got %+v", detail)
	}
	user.call("POST", "runs/"+apply2ID+"/approve", map[string]string{"hash": apply2Hash}, 409, nil)

	// Subsequent definitive verified receipt resolves apply1 and releases apply2.
	if err := os.MkdirAll(filepath.Join(spool, apply1ID), 0700); err != nil {
		t.Fatal(err)
	}
	verifiedReceipt, _ := json.Marshal(map[string]any{
		"status": "verified",
		"result": map[string]any{
			"repository": "fixture/one", "base": base, "artifactDigest": patch1Digest, "artifactBytes": patch1Bytes,
			"files": []string{"a.go"}, "diffVerified": true, "verification": "Applied cleanly",
		},
	})
	if err := atomicFile(filepath.Join(spool, apply1ID, "result.json"), verifiedReceipt); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "runs/"+apply1ID+"/reconcile", map[string]string{"hash": apply1Hash}, 200, nil)
	workApply(apply1ID)
	user.call("GET", "runs/"+apply1ID, nil, 200, &detail)
	if detail.State != "verified" || detail.CanReconcile {
		t.Fatalf("expected verified coding.apply with can_reconcile=false, got %+v", detail)
	}
	user.call("POST", "runs/"+apply2ID+"/approve", map[string]string{"hash": apply2Hash}, 200, nil)

	// Also verify exhausting both recovery checks on an uncertain coding.apply disables can_reconcile and rejects a 3rd reconcile.
	if _, err := a.db.Exec(ctx, `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE owner=$1 AND kind='run' AND target=$2`, user.owner, apply2ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE runs SET state='uncertain',started_at=now(),outcome='{"error":"Runner timed out"}'::jsonb WHERE owner=$1 AND id=$2`, user.owner, apply2ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		user.call("POST", "runs/"+apply2ID+"/reconcile", map[string]string{"hash": apply2Hash}, 200, nil)
		workApply(apply2ID)
	}
	user.call("GET", "runs/"+apply2ID, nil, 200, &detail)
	if detail.State != "uncertain" || detail.CanReconcile {
		t.Fatalf("expected exhausted uncertain coding.apply with can_reconcile=false, got %+v", detail)
	}
	user.call("POST", "runs/"+apply2ID+"/reconcile", map[string]string{"hash": apply2Hash}, 409, nil)
}
