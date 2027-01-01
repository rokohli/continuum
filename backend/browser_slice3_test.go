package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/tools"
)

func writeBrowserRegistryWithTime(t *testing.T, spool string, updatedAt time.Time, available bool, hosts []map[string]any) {
	t.Helper()
	regDir := filepath.Join(spool, "registry")
	if err := os.MkdirAll(regDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"updatedAt":    updatedAt.UTC().Format(time.RFC3339),
		"repositories": map[string]string{},
		"providers":    []any{},
		"browser": map[string]any{
			"available":    available,
			"runtime":      "playwright-core/1.65.1",
			"loopbackOnly": true,
			"hosts":        hosts,
		},
	}
	raw, _ := json.Marshal(payload)
	if err := os.WriteFile(filepath.Join(regDir, "status.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func sealSubmit(urlStr, hostID, profileID, obsID, domHash, target string, formValues map[string]string, policyVersion int) string {
	return execengine.SealComputerUseAction(core.ComputerUseActionRequest{
		Tool:                "browser.submit",
		Mode:                "browser",
		ActionKind:          "write",
		Operation:           "submit",
		Destination:         urlStr,
		Target:              target,
		Payload:             formValues,
		HostID:              hostID,
		ProfileID:           profileID,
		ObservationRunID:    obsID,
		DOMHash:             domHash,
		SealedPolicyVersion: policyVersion,
	}, urlStr, strings.ToLower(strings.TrimSpace(profileID)), policyVersion)
}

func TestBrowserSlice3RuntimeAgreementAndWrongHostIsolation(t *testing.T) {
	a, user, spool, hostA, fpA := setupBrowserSlice2(t, true)
	fpB := strings.Repeat("b", 64)
	var pairedB struct {
		Host computerUseHost `json:"host"`
	}
	user.call("POST", "computer-use/hosts", map[string]any{
		"label":          "host-b",
		"fingerprint":    fpB,
		"profileId":      "continuum-other",
		"browserAllowed": true,
	}, 201, &pairedB)

	var policy computerUsePolicy
	user.call("GET", "computer-use/policy", nil, 200, &policy)
	if !policy.RuntimeAvailable {
		t.Fatalf("expected runtimeAvailable=true when hostA matches registry")
	}

	// Host A is ready in registry, Host B is NOT. Wrong-host readiness must NEVER satisfy gate for Host B.
	var gateB computerUseGateResult
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool":        "browser.inspect",
		"mode":        "browser",
		"actionKind":  "read",
		"operation":   "inspect",
		"destination": "http://127.0.0.1:43210/form",
		"hostId":      pairedB.Host.ID,
		"profileId":   "continuum-other",
	}, 409, &gateB)
	if gateB.Allowed || gateB.Status != "runtime_unavailable" {
		t.Fatalf("expected wrong-host runner readiness rejected for host B, got %+v", gateB)
	}

	// Missing registry -> policy read, policy endpoint, gate evaluate, and dispatch all agree (unavailable).
	_ = os.Remove(filepath.Join(spool, "registry", "status.json"))
	user.call("GET", "computer-use/policy", nil, 200, &policy)
	if policy.RuntimeAvailable {
		t.Fatalf("expected runtimeAvailable=false when registry missing")
	}
	loaded, err := a.loadComputerUsePolicyTx(t.Context(), a.db, user.owner)
	if err != nil || loaded.RuntimeAvailable {
		t.Fatalf("expected LoadComputerUsePolicyTx runtimeAvailable=false, got %+v err=%v", loaded, err)
	}
	var gateMissing computerUseGateResult
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool":        "browser.inspect",
		"mode":        "browser",
		"actionKind":  "read",
		"operation":   "inspect",
		"destination": "http://127.0.0.1:43210/form",
		"hostId":      hostA,
		"profileId":   "continuum-local",
	}, 409, &gateMissing)
	if gateMissing.Allowed {
		t.Fatalf("expected gate denied when registry missing, got %+v", gateMissing)
	}

	// Stale registry (>2m old) -> unavailable everywhere.
	writeBrowserRegistryWithTime(t, spool, time.Now().Add(-5*time.Minute), true, []map[string]any{{
		"profileId": "continuum-local", "fingerprint": fpA, "runtime": "playwright-core/1.65.1", "loopbackOnly": true,
	}})
	user.call("GET", "computer-use/policy", nil, 200, &policy)
	if policy.RuntimeAvailable {
		t.Fatalf("expected runtimeAvailable=false when registry stale")
	}
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.inspect", "mode": "browser", "actionKind": "read", "operation": "inspect",
		"destination": "http://127.0.0.1:43210/form", "hostId": hostA, "profileId": "continuum-local",
	}, 409, nil)

	// Unavailable runner flag -> unavailable everywhere, and queued inspect does NOT write request.json.
	writeBrowserRegistryWithTime(t, spool, time.Now(), false, []map[string]any{})
	user.call("GET", "computer-use/policy", nil, 200, &policy)
	if policy.RuntimeAvailable {
		t.Fatalf("expected runtimeAvailable=false when browser.available=false")
	}
	p := tools.Action{URL: "http://127.0.0.1:43210/form", HostID: hostA, ProfileID: "continuum-local", Expected: strconv.Itoa(policy.PolicyVersion)}
	pRaw, _ := json.Marshal(p)
	var runID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state)
 VALUES($1,'browser.inspect',$2::jsonb,$3,'queued') RETURNING id`, user.owner, pRaw, digest(pRaw)).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	_, _ = a.db.Exec(t.Context(), `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, user.owner, runID)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(spool, runID, "request.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected zero spool requests when runner unavailable")
	}

	// Restore fresh registry for hostA, then revoke hostA -> policy, gate, and dispatch all deny.
	writeBrowserRegistry(t, spool, "continuum-local", fpA, true)
	user.call("DELETE", "computer-use/hosts/"+hostA, nil, 200, nil)
	user.call("GET", "computer-use/policy", nil, 200, &policy)
	if policy.RuntimeAvailable {
		t.Fatalf("expected runtimeAvailable=false after paired host revoked")
	}
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.inspect", "mode": "browser", "actionKind": "read", "operation": "inspect",
		"destination": "http://127.0.0.1:43210/form", "hostId": hostA, "profileId": "continuum-local",
	}, 403, nil)
}

func TestBrowserSlice3ObservationsLegacyReplayAndMismatches(t *testing.T) {
	a, user, spool, hostID, fp := setupBrowserSlice2(t, true)
	other := register(t, a)
	var policy computerUsePolicy
	user.call("GET", "computer-use/policy", nil, 200, &policy)

	// Pair a second host for mismatch test (not in registry).
	var otherHost struct {
		Host computerUseHost `json:"host"`
	}
	fp2 := strings.Repeat("d", 64)
	writeBrowserRegistryWithTime(t, spool, time.Now(), true, []map[string]any{
		{"profileId": "continuum-local", "fingerprint": fp, "runtime": "playwright-core/1.65.1", "loopbackOnly": true},
		{"profileId": "continuum-second", "fingerprint": fp2, "runtime": "playwright-core/1.65.1", "loopbackOnly": true},
	})
	user.call("POST", "computer-use/hosts", map[string]any{
		"label": "second-host", "fingerprint": fp2, "profileId": "continuum-second", "browserAllowed": true,
	}, 201, &otherHost)
	user.call("GET", "computer-use/policy", nil, 200, &policy)

	domHash := strings.Repeat("e", 64)
	// 1. Atomic observation persistence + idempotent replay (cannot extend expires_at).
	inspectPayload := tools.Action{
		URL:       "http://127.0.0.1:43210/form",
		HostID:    hostID,
		ProfileID: "continuum-local",
		Expected:  strconv.Itoa(policy.PolicyVersion),
	}
	ipRaw, _ := json.Marshal(inspectPayload)
	var obsID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,started_at)
 VALUES($1,'browser.inspect',$2::jsonb,$3,'executing',now()) RETURNING id`,
		user.owner, ipRaw, digest(ipRaw)).Scan(&obsID); err != nil {
		t.Fatal(err)
	}
	var jobID, lease string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO jobs(owner,kind,target,lease_token,lease_until)
 VALUES($1,'run',$2,gen_random_uuid(),now()+interval '30 seconds') RETURNING id,lease_token`, user.owner, obsID).Scan(&jobID, &lease); err != nil {
		t.Fatal(err)
	}
	receipt, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"origin":           "http://127.0.0.1:43210",
			"url":              "http://127.0.0.1:43210/form",
			"domHash":          domHash,
			"profileId":        "continuum-local",
			"takeoverRequired": false,
			"text":             "Form ready",
		},
	})
	j := job{id: jobID, owner: user.owner, kind: "run", target: obsID, lease: lease, attempt: 1}
	r := runRecord{ID: obsID, Owner: user.owner, Tool: "browser.inspect", Payload: inspectPayload, State: "executing"}
	if err := a.finishBrowserInspectReceipt(t.Context(), j, r, receipt); err != nil {
		t.Fatal(err)
	}
	var firstExp time.Time
	if err := a.db.QueryRow(t.Context(), `SELECT expires_at FROM browser_observations WHERE owner=$1 AND inspect_run_id=$2`, user.owner, obsID).Scan(&firstExp); err != nil {
		t.Fatalf("expected persisted browser_observations row, err=%v", err)
	}
	// Backdate expires_at slightly and replay receipt -> expires_at must NOT change.
	earlierExp := firstExp.Add(-2 * time.Minute)
	if _, err := a.db.Exec(t.Context(), `UPDATE browser_observations SET expires_at=$3 WHERE owner=$1 AND inspect_run_id=$2`, user.owner, obsID, earlierExp); err != nil {
		t.Fatal(err)
	}
	if err := a.finishBrowserInspectReceipt(t.Context(), j, r, receipt); err != nil {
		t.Fatal(err)
	}
	var afterReplayExp time.Time
	if err := a.db.QueryRow(t.Context(), `SELECT expires_at FROM browser_observations WHERE owner=$1 AND inspect_run_id=$2`, user.owner, obsID).Scan(&afterReplayExp); err != nil {
		t.Fatal(err)
	}
	if !afterReplayExp.Equal(earlierExp) {
		t.Fatalf("receipt replay must not extend expires_at: want %v got %v", earlierExp, afterReplayExp)
	}

	// 2. Legacy observed inspect run WITHOUT browser_observations row is rejected with 409.
	var legacyID string
	legacyOutcome, _ := json.Marshal(map[string]any{
		"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form", "domHash": domHash,
	})
	if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,outcome)
 VALUES($1,'browser.inspect',$2::jsonb,$3,'observed',$4::jsonb) RETURNING id`,
		user.owner, ipRaw, digest(ipRaw), legacyOutcome).Scan(&legacyID); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "runs", map[string]any{
		"tool": "browser.submit",
		"payload": map[string]any{
			"url":              "http://127.0.0.1:43210/form",
			"hostId":           hostID,
			"profileId":        "continuum-local",
			"expected":         strconv.Itoa(policy.PolicyVersion),
			"observationRunId": legacyID,
			"domHash":          domHash,
			"targetSelector":   "form#feedback",
			"formValues":       map[string]string{"name": "Ada"},
			"actionHash":       sealSubmit("http://127.0.0.1:43210/form", hostID, "continuum-local", legacyID, domHash, "form#feedback", map[string]string{"name": "Ada"}, policy.PolicyVersion),
		},
	}, 409, nil)

	// 3. Mismatches: other owner, wrong host, wrong profile, wrong URL, wrong DOM hash all fail with 409.
	submitBody := func(u, h, prof, oid, dh string) map[string]any {
		return map[string]any{
			"tool": "browser.submit",
			"payload": map[string]any{
				"url": u, "hostId": h, "profileId": prof,
				"expected":         strconv.Itoa(policy.PolicyVersion),
				"observationRunId": oid, "domHash": dh,
				"targetSelector": "form#feedback",
				"formValues":     map[string]string{"name": "Ada"},
				"actionHash":     sealSubmit(u, h, prof, oid, dh, "form#feedback", map[string]string{"name": "Ada"}, policy.PolicyVersion),
			},
		}
	}
	user.call("POST", "runs", submitBody("http://127.0.0.1:43210/form", otherHost.Host.ID, "continuum-second", obsID, domHash), 409, nil)
	user.call("POST", "runs", submitBody("http://127.0.0.1:43210/form", hostID, "continuum-second", obsID, domHash), 409, nil)
	user.call("POST", "runs", submitBody("http://127.0.0.1:43210/other", hostID, "continuum-local", obsID, domHash), 409, nil)
	user.call("POST", "runs", submitBody("http://127.0.0.1:43210/form", hostID, "continuum-local", obsID, strings.Repeat("9", 64)), 409, nil)
	other.call("POST", "runs", submitBody("http://127.0.0.1:43210/form", hostID, "continuum-local", obsID, domHash), 403, nil)

	// 4. Expired observation is rejected at prepare with 409.
	if _, err := a.db.Exec(t.Context(), `UPDATE browser_observations SET expires_at=now()-interval '1 second' WHERE owner=$1 AND inspect_run_id=$2`, user.owner, obsID); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "runs", submitBody("http://127.0.0.1:43210/form", hostID, "continuum-local", obsID, domHash), 409, nil)
}

func TestBrowserSlice3StageInvalidationReturns409AndCancelsZeroSpool(t *testing.T) {
	a, user, spool, hostID, fp := setupBrowserSlice2(t, true)
	var policy computerUsePolicy
	user.call("GET", "computer-use/policy", nil, 200, &policy)
	domHash := strings.Repeat("c", 64)

	prepare := func() (string, string, string) {
		t.Helper()
		user.call("GET", "computer-use/policy", nil, 200, &policy)
		obsID := insertObservedInspection(t, a, user.owner, "http://127.0.0.1:43210/form", hostID, "continuum-local", policy.PolicyVersion, domHash)
		var created struct {
			ID   string `json:"id"`
			Hash string `json:"hash"`
		}
		user.call("POST", "runs", map[string]any{
			"tool": "browser.submit",
			"payload": map[string]any{
				"url":              "http://127.0.0.1:43210/form",
				"hostId":           hostID,
				"profileId":        "continuum-local",
				"expected":         strconv.Itoa(policy.PolicyVersion),
				"observationRunId": obsID,
				"domHash":          domHash,
				"targetSelector":   "form#feedback",
				"formValues":       map[string]string{"name": "Ada"},
				"actionHash":       sealSubmit("http://127.0.0.1:43210/form", hostID, "continuum-local", obsID, domHash, "form#feedback", map[string]string{"name": "Ada"}, policy.PolicyVersion),
			},
		}, 201, &created)
		return created.ID, created.Hash, obsID
	}

	// Case A: Emergency stop between prepare and approve returns HTTP 409.
	runA, hashA, _ := prepare()
	user.call("POST", "computer-use/stop", map[string]string{"reason": "stop before approve"}, 200, nil)
	user.call("POST", "runs/"+runA+"/approve", map[string]string{"hash": hashA}, 409, nil)
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled": true, "allowWrites": true, "isolatedProfile": true,
		"credentialMode": "owner_takeover_only", "allowedOrigins": []string{"http://127.0.0.1:43210"},
		"clearEmergencyStop": true,
	}, 200, nil)

	// Case B: Observation expiry between prepare and approve returns HTTP 409.
	runB, hashB, obsB := prepare()
	_, _ = a.db.Exec(t.Context(), `UPDATE browser_observations SET expires_at=now()-interval '1 second' WHERE owner=$1 AND inspect_run_id=$2`, user.owner, obsB)
	user.call("POST", "runs/"+runB+"/approve", map[string]string{"hash": hashB}, 409, nil)

	// Case C: Observation expires AFTER approve, before worker dispatch -> cancels cleanly with ZERO spool requests!
	runC, hashC, obsC := prepare()
	user.call("POST", "runs/"+runC+"/approve", map[string]string{"hash": hashC}, 200, nil)
	_, _ = a.db.Exec(t.Context(), `UPDATE browser_observations SET expires_at=now()-interval '1 second' WHERE owner=$1 AND inspect_run_id=$2`, user.owner, obsC)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	var stateC string
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, runC).Scan(&stateC); err != nil || stateC != "cancelled" {
		t.Fatalf("expected cancelled state on expired-at-dispatch submit, got state=%q err=%v", stateC, err)
	}
	if _, err := os.Stat(filepath.Join(spool, runC, "request.json")); !os.IsNotExist(err) {
		t.Fatalf("expected zero spool request for invalidated submit")
	}

	// Case D: Policy drift between approve and dispatch -> cancels cleanly with ZERO spool requests!
	runD, hashD, _ := prepare()
	user.call("POST", "runs/"+runD+"/approve", map[string]string{"hash": hashD}, 200, nil)
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled": true, "allowWrites": true, "isolatedProfile": true,
		"credentialMode": "owner_takeover_only", "allowedOrigins": []string{"http://127.0.0.1:43210"},
	}, 200, nil)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	var stateD string
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, runD).Scan(&stateD); err != nil || stateD != "cancelled" {
		t.Fatalf("expected cancelled state on policy-drift-at-dispatch submit, got state=%q err=%v", stateD, err)
	}
	if _, err := os.Stat(filepath.Join(spool, runD, "request.json")); !os.IsNotExist(err) {
		t.Fatalf("expected zero spool request for policy-drifted submit")
	}

	// Case E: Host revocation between prepare and approve -> HTTP 409 (and cancelled).
	runE, hashE, _ := prepare()
	user.call("DELETE", "computer-use/hosts/"+hostID, nil, 200, nil)
	user.call("POST", "runs/"+runE+"/approve", map[string]string{"hash": hashE}, 409, nil)
	_ = fp
}

func TestBrowserSlice3ReceiptTableWaitingLegacyAndReconciliation(t *testing.T) {
	a, user, spool, hostID, _ := setupBrowserSlice2(t, true)
	var policy computerUsePolicy
	user.call("GET", "computer-use/policy", nil, 200, &policy)
	preHash := strings.Repeat("1", 64)
	postHash := strings.Repeat("2", 64)

	insertExecSubmit := func() (runRecord, job) {
		t.Helper()
		obsID := insertObservedInspection(t, a, user.owner, "http://127.0.0.1:43210/form", hostID, "continuum-local", policy.PolicyVersion, preHash)
		p := tools.Action{
			URL: "http://127.0.0.1:43210/form", HostID: hostID, ProfileID: "continuum-local",
			Expected: strconv.Itoa(policy.PolicyVersion), ObservationRunID: obsID, DOMHash: preHash,
			TargetSelector: "form#feedback", FormValues: map[string]string{"name": "Ada", "note": "Verified note"},
			ActionHash: sealSubmit("http://127.0.0.1:43210/form", hostID, "continuum-local", obsID, preHash, "form#feedback", map[string]string{"name": "Ada", "note": "Verified note"}, policy.PolicyVersion),
		}
		pRaw, _ := json.Marshal(p)
		var runID string
		if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,started_at)
 VALUES($1,'browser.submit',$2::jsonb,$3,'executing',now()) RETURNING id`, user.owner, pRaw, digest(pRaw)).Scan(&runID); err != nil {
			t.Fatal(err)
		}
		var jobID, lease string
		if err := a.db.QueryRow(t.Context(), `INSERT INTO jobs(owner,kind,target,lease_token,lease_until)
 VALUES($1,'run',$2,gen_random_uuid(),now()+interval '30 seconds') RETURNING id,lease_token`, user.owner, runID).Scan(&jobID, &lease); err != nil {
			t.Fatal(err)
		}
		return runRecord{ID: runID, Owner: user.owner, Tool: "browser.submit", Payload: p, State: "executing"}, job{id: jobID, owner: user.owner, kind: "run", target: runID, lease: lease, attempt: 1}
	}

	// 1. owner_takeover_required -> state='waiting', preserves takeoverReason, pauses workflow, resumable via fresh inspect.
	var wfID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO workflows(owner,goal,plan_hash,step_count,approved_at,expires_at)
 VALUES($1,'Takeover pause test','ph1',1,now(),now()+interval '10 minutes') RETURNING id`, user.owner).Scan(&wfID); err != nil {
		t.Fatal(err)
	}
	rTake, jTake := insertExecSubmit()
	_, _ = a.db.Exec(t.Context(), `UPDATE runs SET workflow=$3,workflow_step=1 WHERE owner=$1 AND id=$2`, user.owner, rTake.ID, wfID)
	rTake.Workflow = wfID
	takeReceipt, _ := json.Marshal(map[string]any{
		"status": "owner_takeover_required",
		"result": map[string]any{
			"origin": "http://127.0.0.1:43210", "takeoverReason": "captcha_challenge", "text": "secret_page_cookie=abc123",
		},
	})
	if err := a.finishBrowserSubmitReceipt(t.Context(), jTake, rTake, takeReceipt); err != nil {
		t.Fatal(err)
	}
	var wfState, runState string
	var takeOutcome []byte
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM workflow_status WHERE owner=$1 AND id=$2`, user.owner, wfID).Scan(&wfState); err != nil || wfState != "waiting" {
		t.Fatalf("expected associated workflow paused in waiting state, got %q err=%v", wfState, err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT state,outcome FROM runs WHERE owner=$1 AND id=$2`, user.owner, rTake.ID).Scan(&runState, &takeOutcome); err != nil || runState != "waiting" {
		t.Fatalf("expected waiting run state for takeover, got %q err=%v", runState, err)
	}
	if !strings.Contains(string(takeOutcome), "captcha_challenge") || strings.Contains(string(takeOutcome), "abc123") {
		t.Fatalf("expected redacted takeoverReason preserved, got %s", string(takeOutcome))
	}

	// 2. Legacy paused run (owner_takeover_required state) remains resumable via POST /api/runs/{id}/resume.
	rLegacy, _ := insertExecSubmit()
	pLegacyRaw, _ := json.Marshal(rLegacy.Payload)
	_, _ = a.db.Exec(t.Context(), `UPDATE runs SET state='owner_takeover_required',outcome='{"takeoverRequired":true,"takeoverReason":"login_form"}'::jsonb WHERE owner=$1 AND id=$2`, user.owner, rLegacy.ID)
	var resumeLegacy struct {
		State                 string `json:"state"`
		FreshObservationRunID string `json:"freshObservationRunId"`
	}
	user.call("POST", "runs/"+rLegacy.ID+"/resume", map[string]string{"hash": digest(pLegacyRaw)}, 200, &resumeLegacy)
	if resumeLegacy.State != "cancelled" || !core.UUIDRE.MatchString(resumeLegacy.FreshObservationRunID) {
		t.Fatalf("expected legacy owner_takeover_required run resumable, got %+v", resumeLegacy)
	}
	_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false WHERE owner=$1 AND kind='run' AND target=$2`, user.owner, resumeLegacy.FreshObservationRunID)

	// 3. stale_observation & ambiguous_target -> failed, non-retryable, clear nextStep, scrubbed secrets.
	for _, code := range []string{"stale_observation", "ambiguous_target"} {
		rec, jb := insertExecSubmit()
		rawRec, _ := json.Marshal(map[string]any{
			"status": code,
			"result": map[string]any{"error": "Failed due to Authorization: Bearer SECRET_XYZ_99"},
		})
		if err := a.finishBrowserSubmitReceipt(t.Context(), jb, rec, rawRec); err != nil {
			t.Fatal(err)
		}
		var st string
		var outRaw []byte
		if err := a.db.QueryRow(t.Context(), `SELECT state,outcome FROM runs WHERE owner=$1 AND id=$2`, user.owner, rec.ID).Scan(&st, &outRaw); err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(outRaw, &out); err != nil {
			t.Fatal(err)
		}
		if st != "failed" || out["retryable"] != false || out["failureCode"] != code || !strings.Contains(string(outRaw), "Inspect the page again") || strings.Contains(string(outRaw), "SECRET_XYZ_99") {
			t.Fatalf("unexpected %s outcome: state=%q out=%s", code, st, string(outRaw))
		}
	}

	// 4. verified without read-back evidence downgrades to uncertain.
	rNoEvidence, jNoEvidence := insertExecSubmit()
	noEvRaw, _ := json.Marshal(map[string]any{
		"status": "verified",
		"result": map[string]any{"readBackVerified": true, "submitted": true},
	})
	if err := a.finishBrowserSubmitReceipt(t.Context(), jNoEvidence, rNoEvidence, noEvRaw); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, rNoEvidence.ID).Scan(&runState); err != nil || runState != "uncertain" {
		t.Fatalf("expected verified without read-back evidence downgraded to uncertain, got %q", runState)
	}

	// 5. Uncertain reconciliation via linked fresh browser.inspect (zero additional browser.submit POSTs!).
	// Case 5a: Inconclusive read-only inspect keeps parent uncertain.
	rUnc, jUnc := insertExecSubmit()
	uncRaw, _ := json.Marshal(map[string]any{
		"status": "uncertain",
		"result": map[string]any{"submitted": true, "readBackVerified": false, "error": "timeout token=SECRET_REC_1"},
	})
	if err := a.finishBrowserSubmitReceipt(t.Context(), jUnc, rUnc, uncRaw); err != nil {
		t.Fatal(err)
	}
	_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jUnc.id)
	var uncHash string
	_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rUnc.ID).Scan(&uncHash)
	var recResp struct {
		State               string `json:"state"`
		ReconciliationRunID string `json:"reconciliationRunId"`
	}
	user.call("POST", "runs/"+rUnc.ID+"/reconcile", map[string]string{"hash": uncHash}, 200, &recResp)
	if recResp.State != "uncertain" || !core.UUIDRE.MatchString(recResp.ReconciliationRunID) {
		t.Fatalf("expected linked reconciliation inspect scheduled, got %+v", recResp)
	}
	// Pre-populate inconclusive result.json (same preHash, form still present) and run worker.
	dirInc := filepath.Join(spool, recResp.ReconciliationRunID)
	_ = os.MkdirAll(dirInc, 0o700)
	incRes, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
			"domHash": preHash, "profileId": "continuum-local", "text": "Still showing form",
		},
	})
	_ = os.WriteFile(filepath.Join(dirInc, "result.json"), incRes, 0o600)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	var parentOut []byte
	if err := a.db.QueryRow(t.Context(), `SELECT state,outcome FROM runs WHERE owner=$1 AND id=$2`, user.owner, rUnc.ID).Scan(&runState, &parentOut); err != nil {
		t.Fatal(err)
	}
	if runState != "uncertain" || strings.Contains(string(parentOut), "SECRET_REC_1") {
		t.Fatalf("expected inconclusive reconciliation to keep parent uncertain and redacted, got state=%q out=%s", runState, string(parentOut))
	}

	// Case 5b: Conclusive read-only inspect (confirmation present, form absent, submitted values echoed, new domHash) promotes parent to verified with ZERO new browser.submit runs.
	var submitCountBefore int
	_ = a.db.QueryRow(t.Context(), `SELECT count(*) FROM runs WHERE owner=$1 AND tool='browser.submit'`, user.owner).Scan(&submitCountBefore)
	user.call("POST", "runs/"+rUnc.ID+"/reconcile", map[string]string{"hash": uncHash}, 200, &recResp)
	dirVer := filepath.Join(spool, recResp.ReconciliationRunID)
	_ = os.MkdirAll(dirVer, 0o700)
	verRes, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
			"httpStatus": 200,
			"domHash": postHash, "profileId": "continuum-local",
			"formCount": 0, "formsComplete": true,
			"confirmationText": "Confirmation saved",
			"text": "Confirmation saved: Ada — Verified note",
		},
	})
	_ = os.WriteFile(filepath.Join(dirVer, "result.json"), verRes, 0o600)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT state,outcome FROM runs WHERE owner=$1 AND id=$2`, user.owner, rUnc.ID).Scan(&runState, &parentOut); err != nil {
		t.Fatal(err)
	}
	var parentOutMap map[string]any
	_ = json.Unmarshal(parentOut, &parentOutMap)
	if runState != "verified" || parentOutMap["readBackVerified"] != true || !strings.Contains(string(parentOut), recResp.ReconciliationRunID) {
		t.Fatalf("expected conclusive read-only inspect to verify parent submit, got state=%q out=%s", runState, string(parentOut))
	}
	var submitCountAfter int
	_ = a.db.QueryRow(t.Context(), `SELECT count(*) FROM runs WHERE owner=$1 AND tool='browser.submit'`, user.owner).Scan(&submitCountAfter)
	if submitCountAfter != submitCountBefore {
		t.Fatalf("reconciliation must never create another browser.submit run: before=%d after=%d", submitCountBefore, submitCountAfter)
	}

	// Case 5c: Matching postDomHash from an uncertain validation-error receipt MUST NOT promote to verified without affirmative evidence.
	rValErr, jValErr := insertExecSubmit()
	valErrRaw, _ := json.Marshal(map[string]any{
		"status": "uncertain",
		"result": map[string]any{
			"submitted": true, "readBackVerified": false, "postDomHash": postHash,
			"error": "validation alert returned",
		},
	})
	if err := a.finishBrowserSubmitReceipt(t.Context(), jValErr, rValErr, valErrRaw); err != nil {
		t.Fatal(err)
	}
	_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jValErr.id)
	var valErrHash string
	_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rValErr.ID).Scan(&valErrHash)
	user.call("POST", "runs/"+rValErr.ID+"/reconcile", map[string]string{"hash": valErrHash}, 200, &recResp)
	dirValErr := filepath.Join(spool, recResp.ReconciliationRunID)
	_ = os.MkdirAll(dirValErr, 0o700)
	valErrInspect, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
			"domHash": postHash, "profileId": "continuum-local",
			"text":  "Validation error: please review fields",
			"forms": []map[string]any{{"selector": "form#feedback", "method": "POST"}},
		},
	})
	_ = os.WriteFile(filepath.Join(dirValErr, "result.json"), valErrInspect, 0o600)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, rValErr.ID).Scan(&runState); err != nil {
		t.Fatal(err)
	}
	if runState != "uncertain" {
		t.Fatalf("expected matching postDomHash on validation-error page to remain uncertain, got %q", runState)
	}

	// Case 5d: Submit-button TargetSelector still present inside form submitters MUST keep parent uncertain.
	obsBtn := insertObservedInspection(t, a, user.owner, "http://127.0.0.1:43210/form", hostID, "continuum-local", policy.PolicyVersion, preHash)
	btnPayload := tools.Action{
		URL: "http://127.0.0.1:43210/form", HostID: hostID, ProfileID: "continuum-local",
		Expected: strconv.Itoa(policy.PolicyVersion), ObservationRunID: obsBtn, DOMHash: preHash,
		TargetSelector: "#alt-submit", FormValues: map[string]string{"name": "Ada", "note": "Verified note"},
		ActionHash: sealSubmit("http://127.0.0.1:43210/form", hostID, "continuum-local", obsBtn, preHash, "#alt-submit", map[string]string{"name": "Ada", "note": "Verified note"}, policy.PolicyVersion),
	}
	btnRaw, _ := json.Marshal(btnPayload)
	var btnRunID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,outcome,started_at)
 VALUES($1,'browser.submit',$2::jsonb,$3,'uncertain','{"submitted":true,"readBackVerified":false}'::jsonb,now()) RETURNING id`, user.owner, btnRaw, digest(btnRaw)).Scan(&btnRunID); err != nil {
		t.Fatal(err)
	}
	var btnHash string
	_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, btnRunID).Scan(&btnHash)
	user.call("POST", "runs/"+btnRunID+"/reconcile", map[string]string{"hash": btnHash}, 200, &recResp)
	dirBtn := filepath.Join(spool, recResp.ReconciliationRunID)
	_ = os.MkdirAll(dirBtn, 0o700)
	btnInspect, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
			"domHash": postHash, "profileId": "continuum-local",
			"text": "Not saved yet: Ada — Verified note",
			"forms": []map[string]any{{
				"selector":       "form#feedback",
				"method":         "POST",
				"submitSelector": "#primary-submit",
				"submitters": []map[string]any{
					{"selector": "#primary-submit", "method": "POST"},
					{"selector": "#alt-submit", "method": "POST"},
				},
			}},
		},
	})
	_ = os.WriteFile(filepath.Join(dirBtn, "result.json"), btnInspect, 0o600)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, btnRunID).Scan(&runState); err != nil {
		t.Fatal(err)
	}
	if runState != "uncertain" {
		t.Fatalf("expected submit-button target still present in form submitters to remain uncertain, got %q", runState)
	}

	// Case 5e: Uncertain receipt statusText (validation alert) echoed on form-absent page MUST NOT verify parent.
	rAlert, jAlert := insertExecSubmit()
	alertRaw, _ := json.Marshal(map[string]any{
		"status": "uncertain",
		"result": map[string]any{
			"submitted": true, "readBackVerified": false,
			"statusText": "Please enter a valid email",
			"error":      "Submission returned a page alert without confirmation",
		},
	})
	if err := a.finishBrowserSubmitReceipt(t.Context(), jAlert, rAlert, alertRaw); err != nil {
		t.Fatal(err)
	}
	_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jAlert.id)
	var alertHash string
	_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rAlert.ID).Scan(&alertHash)
	user.call("POST", "runs/"+rAlert.ID+"/reconcile", map[string]string{"hash": alertHash}, 200, &recResp)
	dirAlert := filepath.Join(spool, recResp.ReconciliationRunID)
	_ = os.MkdirAll(dirAlert, 0o700)
	alertInspect, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
			"domHash": postHash, "profileId": "continuum-local",
			"statusText": "Please enter a valid email",
			"text":       "Please enter a valid email — Ada — Verified note (not saved)",
		},
	})
	_ = os.WriteFile(filepath.Join(dirAlert, "result.json"), alertInspect, 0o600)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, rAlert.ID).Scan(&runState); err != nil {
		t.Fatal(err)
	}
	if runState != "uncertain" {
		t.Fatalf("expected prior validation alert statusText to keep parent uncertain, got %q", runState)
	}

	// Case 5f: HTTP 4xx/5xx error page or structured alertText MUST keep parent uncertain even without prior statusText.
	for _, tc := range []struct {
		name   string
		result map[string]any
	}{
		{
			name: "http_404_error_page",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 404, "domHash": postHash, "profileId": "continuum-local",
				"text": "Submission not saved: Ada — Verified note",
			},
		},
		{
			name: "structured_alert_text",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"alertText": "Invalid field value",
				"text":      "Invalid field value — Ada — Verified note",
			},
		},
	} {
		rErr, jErr := insertExecSubmit()
		errRaw, _ := json.Marshal(map[string]any{
			"status": "uncertain",
			"result": map[string]any{"submitted": true, "readBackVerified": false, "error": "timeout"},
		})
		if err := a.finishBrowserSubmitReceipt(t.Context(), jErr, rErr, errRaw); err != nil {
			t.Fatal(err)
		}
		_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jErr.id)
		var errHash string
		_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rErr.ID).Scan(&errHash)
		user.call("POST", "runs/"+rErr.ID+"/reconcile", map[string]string{"hash": errHash}, 200, &recResp)
		dirErr := filepath.Join(spool, recResp.ReconciliationRunID)
		_ = os.MkdirAll(dirErr, 0o700)
		inspectBytes, _ := json.Marshal(map[string]any{"status": "observed", "result": tc.result})
		_ = os.WriteFile(filepath.Join(dirErr, "result.json"), inspectBytes, 0o600)
		if err := a.workOne(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, rErr.ID).Scan(&runState); err != nil {
			t.Fatal(err)
		}
		if runState != "uncertain" {
			t.Fatalf("case %s: expected uncertain state, got %q", tc.name, runState)
		}
	}

	// Case 5g: Structured confirmationText with negative wording or echoing a prior alert MUST keep parent uncertain,
	// while genuinely affirmative confirmationText on a clean form-absent HTTP 200 page MUST verify it.
	for _, tc := range []struct {
		name       string
		priorAlert string
		result     map[string]any
		wantState  string
	}{
		{
			name: "negative_role_status_confirmation_text",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"confirmationText": "Submission not saved",
				"text":             "Submission not saved — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name:       "confirmation_text_echoing_prior_alert",
			priorAlert: "Please review email",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"confirmationText": "Please review email",
				"text":             "Please review email — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "affirmative_confirmation_text",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"confirmationText": "Request saved",
				"text":             "Request saved — Ada — Verified note",
			},
			wantState: "verified",
		},
		{
			name: "redacted_only_confirmation_text",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"confirmationText": "[REDACTED]",
				"text":             "[REDACTED] — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "missing_http_status_fails_closed",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"confirmationText": "Request saved",
				"text":             "Request saved — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "body_text_without_structured_confirmation_element",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"text": "Your previous draft was saved: Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "unconfirmed_word_does_not_match_confirmed",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"confirmationText": "Order unconfirmed",
				"text":             "Order unconfirmed — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "generic_non_affirmative_confirmation_text",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"confirmationText": "Please check your submission and try again",
				"text":             "Please check your submission and try again — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "curly_apostrophe_negation_rejected",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"confirmationText": "Your request wasn\u2019t saved",
				"text":             "Your request wasn\u2019t saved — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "confirmation_saved_code_verified",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 0, "formsComplete": true,
				"confirmationText": "Confirmation: SAVED-OK-42",
				"text":             "Confirmation: SAVED-OK-42 — Ada — Verified note",
			},
			wantState: "verified",
		},
	} {
		rCfg, jCfg := insertExecSubmit()
		resMap := map[string]any{"submitted": true, "readBackVerified": false, "error": "timeout"}
		if tc.priorAlert != "" {
			resMap["statusText"] = tc.priorAlert
		}
		cfgRaw, _ := json.Marshal(map[string]any{"status": "uncertain", "result": resMap})
		if err := a.finishBrowserSubmitReceipt(t.Context(), jCfg, rCfg, cfgRaw); err != nil {
			t.Fatal(err)
		}
		_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jCfg.id)
		var cfgHash string
		_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rCfg.ID).Scan(&cfgHash)
		user.call("POST", "runs/"+rCfg.ID+"/reconcile", map[string]string{"hash": cfgHash}, 200, &recResp)
		dirCfg := filepath.Join(spool, recResp.ReconciliationRunID)
		_ = os.MkdirAll(dirCfg, 0o700)
		inspectBytes, _ := json.Marshal(map[string]any{"status": "observed", "result": tc.result})
		_ = os.WriteFile(filepath.Join(dirCfg, "result.json"), inspectBytes, 0o600)
		if err := a.workOne(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, rCfg.ID).Scan(&runState); err != nil {
			t.Fatal(err)
		}
		if runState != tc.wantState {
			t.Fatalf("case %s: expected %q, got %q", tc.name, tc.wantState, runState)
		}
	}

	// Case 5i: Incomplete form/submitter inspection receipts MUST keep parent uncertain;
	// only complete receipts that prove the target absent can promote to verified.
	sixForms := make([]map[string]any, 0, 6)
	for i := 1; i <= 6; i++ {
		sixForms = append(sixForms, map[string]any{
			"selector":       fmt.Sprintf("form#other-%d", i),
			"method":         "POST",
			"submitSelector": fmt.Sprintf("#other-submit-%d", i),
			"submitterCount": 1,
			"submitters":     []map[string]any{{"selector": fmt.Sprintf("#other-submit-%d", i), "method": "POST"}},
		})
	}
	eightSubmitters := make([]map[string]any, 0, 8)
	for i := 1; i <= 8; i++ {
		eightSubmitters = append(eightSubmitters, map[string]any{"selector": fmt.Sprintf("#btn-%d", i), "method": "POST"})
	}
	for _, tc := range []struct {
		name      string
		result    map[string]any
		wantState string
	}{
		{
			name: "seventh_form_truncated",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 7, "formsComplete": false, "forms": sixForms,
				"confirmationText": "Request saved",
				"text":             "Request saved — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "ninth_submitter_truncated",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 1, "formsComplete": false,
				"forms": []map[string]any{{
					"selector":       "form#other-1",
					"method":         "POST",
					"submitSelector": "#btn-1",
					"submitterCount": 9,
					"submitters":     eightSubmitters,
				}},
				"confirmationText": "Request saved",
				"text":             "Request saved — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "missing_completeness_metadata",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"forms":            sixForms,
				"confirmationText": "Request saved",
				"text":             "Request saved — Ada — Verified note",
			},
			wantState: "uncertain",
		},
		{
			name: "complete_forms_target_absent",
			result: map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": 1, "formsComplete": true,
				"forms": []map[string]any{{
					"selector":       "form#other-1",
					"method":         "POST",
					"submitSelector": "#other-submit-1",
					"submitterCount": 1,
					"submitters":     []map[string]any{{"selector": "#other-submit-1", "method": "POST"}},
				}},
				"confirmationText": "Request saved",
				"text":             "Request saved — Ada — Verified note",
			},
			wantState: "verified",
		},
	} {
		rCmp, jCmp := insertExecSubmit()
		cmpRaw, _ := json.Marshal(map[string]any{
			"status": "uncertain",
			"result": map[string]any{"submitted": true, "readBackVerified": false, "error": "timeout"},
		})
		if err := a.finishBrowserSubmitReceipt(t.Context(), jCmp, rCmp, cmpRaw); err != nil {
			t.Fatal(err)
		}
		_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jCmp.id)
		var cmpHash string
		_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rCmp.ID).Scan(&cmpHash)
		user.call("POST", "runs/"+rCmp.ID+"/reconcile", map[string]string{"hash": cmpHash}, 200, &recResp)
		dirCmp := filepath.Join(spool, recResp.ReconciliationRunID)
		_ = os.MkdirAll(dirCmp, 0o700)
		inspectBytes, _ := json.Marshal(map[string]any{"status": "observed", "result": tc.result})
		_ = os.WriteFile(filepath.Join(dirCmp, "result.json"), inspectBytes, 0o600)
		if err := a.workOne(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, rCmp.ID).Scan(&runState); err != nil {
			t.Fatal(err)
		}
		if runState != tc.wantState {
			t.Fatalf("case %s: expected %q, got %q", tc.name, tc.wantState, runState)
		}
	}

	// Case 5h: Uncertain submit with same-origin resultUrl reconciles against resultUrl (off-origin falls back to form URL),
	// and an active reconciliation child blocks duplicate reconcile requests and sets can_reconcile=false.
	rDest, jDest := insertExecSubmit()
	destRaw, _ := json.Marshal(map[string]any{
		"status": "uncertain",
		"result": map[string]any{
			"submitted": true, "readBackVerified": false,
			"resultUrl": "http://127.0.0.1:43210/receipt/99",
			"error":     "timeout before confirmation",
		},
	})
	if err := a.finishBrowserSubmitReceipt(t.Context(), jDest, rDest, destRaw); err != nil {
		t.Fatal(err)
	}
	_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jDest.id)
	var destHash string
	_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rDest.ID).Scan(&destHash)
	user.call("POST", "runs/"+rDest.ID+"/reconcile", map[string]string{"hash": destHash}, 200, &recResp)
	var childURL string
	if err := a.db.QueryRow(t.Context(), `SELECT payload->>'url' FROM runs WHERE owner=$1 AND id=$2`, user.owner, recResp.ReconciliationRunID).Scan(&childURL); err != nil {
		t.Fatal(err)
	}
	if childURL != "http://127.0.0.1:43210/receipt/99" {
		t.Fatalf("expected reconciliation child URL to match recorded resultUrl, got %q", childURL)
	}
	// While child job is active, can_reconcile MUST be false and duplicate reconcile MUST return 409 without consuming attempt 2.
	var detail struct {
		CanReconcile    bool `json:"can_reconcile"`
		WorkflowRetries int  `json:"workflow_retries"`
	}
	user.call("GET", "runs/"+rDest.ID, nil, 200, &detail)
	if detail.CanReconcile || detail.WorkflowRetries != 1 {
		t.Fatalf("expected can_reconcile=false and workflow_retries=1 while child active, got %+v", detail)
	}
	user.call("POST", "runs/"+rDest.ID+"/reconcile", map[string]string{"hash": destHash}, 409, nil)
	user.call("GET", "runs/"+rDest.ID, nil, 200, &detail)
	if detail.WorkflowRetries != 1 {
		t.Fatalf("duplicate reconcile while child active must not burn attempt 2, got %+v", detail)
	}
	// Complete child as inconclusive -> can_reconcile flips back to true.
	dirDest := filepath.Join(spool, recResp.ReconciliationRunID)
	_ = os.MkdirAll(dirDest, 0o700)
	incDest, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/receipt/99",
			"domHash": preHash, "profileId": "continuum-local", "text": "Pending",
		},
	})
	_ = os.WriteFile(filepath.Join(dirDest, "result.json"), incDest, 0o600)
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	user.call("GET", "runs/"+rDest.ID, nil, 200, &detail)
	if !detail.CanReconcile {
		t.Fatalf("expected can_reconcile=true once child completes inconclusively, got %+v", detail)
	}

	// Off-origin resultUrl must fall back to original form URL.
	rOff, jOff := insertExecSubmit()
	offRaw, _ := json.Marshal(map[string]any{
		"status": "uncertain",
		"result": map[string]any{
			"submitted": true, "readBackVerified": false,
			"resultUrl": "http://127.0.0.1:59999/other",
			"error":     "redirected off-origin",
		},
	})
	if err := a.finishBrowserSubmitReceipt(t.Context(), jOff, rOff, offRaw); err != nil {
		t.Fatal(err)
	}
	_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE id=$1`, jOff.id)
	var offHash string
	_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, rOff.ID).Scan(&offHash)
	user.call("POST", "runs/"+rOff.ID+"/reconcile", map[string]string{"hash": offHash}, 200, &recResp)
	if err := a.db.QueryRow(t.Context(), `SELECT payload->>'url' FROM runs WHERE owner=$1 AND id=$2`, user.owner, recResp.ReconciliationRunID).Scan(&childURL); err != nil {
		t.Fatal(err)
	}
	if childURL != "http://127.0.0.1:43210/form" {
		t.Fatalf("expected off-origin resultUrl to fall back to form URL, got %q", childURL)
	}
	_, _ = a.db.Exec(t.Context(), `UPDATE jobs SET active=false WHERE owner=$1 AND kind='run' AND target=$2`, user.owner, recResp.ReconciliationRunID)

	// Case 5j: Selector aliasing (#feedback vs form#feedback) and uncanonicalized CSS selectors
	// (form[action="/submit"]) MUST keep parent uncertain when forms remain on the page.
	for _, tc := range []struct {
		name      string
		targetSel string
		forms     []map[string]any
		wantState string
	}{
		{
			name:      "id_alias_matches_canonical_form",
			targetSel: "#feedback",
			forms: []map[string]any{{
				"selector":       "form#feedback",
				"method":         "POST",
				"submitSelector": "#submit",
				"submitterCount": 1,
				"submitters":     []map[string]any{{"selector": "#submit", "method": "POST"}},
			}},
			wantState: "uncertain",
		},
		{
			name:      "uncanonicalized_css_alias_fails_closed_when_forms_exist",
			targetSel: `form[action="/submit"]`,
			forms: []map[string]any{{
				"selector":       "form#other-1",
				"method":         "POST",
				"submitSelector": "#other-submit-1",
				"submitterCount": 1,
				"submitters":     []map[string]any{{"selector": "#other-submit-1", "method": "POST"}},
			}},
			wantState: "uncertain",
		},
	} {
		obsSel := insertObservedInspection(t, a, user.owner, "http://127.0.0.1:43210/form", hostID, "continuum-local", policy.PolicyVersion, preHash)
		selPayload := tools.Action{
			URL: "http://127.0.0.1:43210/form", HostID: hostID, ProfileID: "continuum-local",
			Expected: strconv.Itoa(policy.PolicyVersion), ObservationRunID: obsSel, DOMHash: preHash,
			TargetSelector: tc.targetSel, FormValues: map[string]string{"name": "Ada", "note": "Verified note"},
			ActionHash: sealSubmit("http://127.0.0.1:43210/form", hostID, "continuum-local", obsSel, preHash, tc.targetSel, map[string]string{"name": "Ada", "note": "Verified note"}, policy.PolicyVersion),
		}
		selRaw, _ := json.Marshal(selPayload)
		var selRunID string
		if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,outcome,started_at)
 VALUES($1,'browser.submit',$2::jsonb,$3,'uncertain','{"submitted":true,"readBackVerified":false}'::jsonb,now()) RETURNING id`, user.owner, selRaw, digest(selRaw)).Scan(&selRunID); err != nil {
			t.Fatal(err)
		}
		var selHash string
		_ = a.db.QueryRow(t.Context(), `SELECT payload_hash FROM runs WHERE owner=$1 AND id=$2`, user.owner, selRunID).Scan(&selHash)
		user.call("POST", "runs/"+selRunID+"/reconcile", map[string]string{"hash": selHash}, 200, &recResp)
		dirSel := filepath.Join(spool, recResp.ReconciliationRunID)
		_ = os.MkdirAll(dirSel, 0o700)
		selInspect, _ := json.Marshal(map[string]any{
			"status": "observed",
			"result": map[string]any{
				"origin": "http://127.0.0.1:43210", "url": "http://127.0.0.1:43210/form",
				"httpStatus": 200, "domHash": postHash, "profileId": "continuum-local",
				"formCount": len(tc.forms), "formsComplete": true, "forms": tc.forms,
				"confirmationText": "Request saved",
				"text":             "Request saved — Ada — Verified note",
			},
		})
		_ = os.WriteFile(filepath.Join(dirSel, "result.json"), selInspect, 0o600)
		if err := a.workOne(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, selRunID).Scan(&runState); err != nil {
			t.Fatal(err)
		}
		if runState != tc.wantState {
			t.Fatalf("case %s: expected %q, got %q", tc.name, tc.wantState, runState)
		}
	}
}
