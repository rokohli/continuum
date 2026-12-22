package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodingArtifactHandoffAndPatchIntegration(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	ctx := t.Context()
	spool := t.TempDir()
	const repo = "fixture/project"
	const base = "1111111111111111111111111111111111111111"
	const driftedHead = "2222222222222222222222222222222222222222"
	t.Setenv("CODING_OWNER_ID", user.owner)
	t.Setenv("CODING_REPOSITORIES", repo)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", filepath.Join(spool, "status.json"))

	publishRegistry := func(head string) {
		t.Helper()
		raw, _ := json.Marshal(codingRegistry{
			UpdatedAt:    time.Now(),
			Repositories: map[string]string{repo: head},
			Providers:    []codingRunnerProvider{{Agent: "codex", Model: "fixture-codex", Intents: []string{"coding", "review"}}},
		})
		if err := atomicFile(filepath.Join(spool, "status.json"), raw); err != nil {
			t.Fatal(err)
		}
	}
	publishRegistry(base)

	const samplePatch = "diff --git a/baseline/app.go b/workspace/app.go\n--- a/baseline/app.go\n+++ b/workspace/app.go\n@@ -1 +1 @@\n-const v = 1\n+const v = 2\n"
	patchDigest := digest([]byte(samplePatch))

	// 1. Tampered artifact manifest in runner receipt is rejected as uncertain.
	tamperedRun := runRecord{
		Owner: user.owner, Tool: "coding.run",
		Payload: action{Repository: repo, Agent: "codex", Model: "fixture-codex", Intent: "coding", Base: base, Prompt: "Bump constant"},
	}
	tamperedDir := t.TempDir()
	tamperedReceipt, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"provider": "codex", "model": "fixture-codex", "base": base,
			"summary": "Updated constant", "diff": samplePatch, "files": []string{"app.go"},
			"artifact": map[string]any{
				"kind": "patch", "runId": "00000000-0000-4000-8000-000000000001",
				"repository": repo, "base": base, "status": "ready",
				"digest": strings.Repeat("0", 64), "bytes": len(samplePatch), "files": []string{"app.go"},
			},
		},
	})
	if err := atomicFile(filepath.Join(tamperedDir, "result.json"), tamperedReceipt); err != nil {
		t.Fatal(err)
	}
	if _, state, err := readCodingReceipt(tamperedDir, tamperedRun); err != nil || state != "uncertain" {
		t.Fatalf("expected tampered artifact receipt to stay uncertain, got state=%q err=%v", state, err)
	}

	// 2. Upstream coding.run produces an observed receipt with normalized artifact manifest.
	var upstream struct {
		ID, Hash string
	}
	user.call("POST", "runs", map[string]any{
		"tool": "coding.run",
		"payload": action{
			Repository: repo, Agent: "codex", Intent: "coding", Base: base, Prompt: "Bump constant to 2",
		},
	}, 201, &upstream)
	user.call("POST", "runs/"+upstream.ID+"/approve", map[string]string{"hash": upstream.Hash}, 200, nil)
	if err := os.MkdirAll(filepath.Join(spool, upstream.ID), 0700); err != nil {
		t.Fatal(err)
	}
	upstreamReceipt, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"provider": "codex", "model": "fixture-codex", "base": base,
			"summary": "Updated app.go constant to 2.",
			"files":   []string{"app.go"},
			"tests":   []string{"go test ./...: passed"},
			"diff":    samplePatch,
			"artifact": map[string]any{
				"kind": "patch", "runId": upstream.ID, "repository": repo, "base": base,
				"status": "ready", "digest": patchDigest, "bytes": len(samplePatch), "files": []string{"app.go"},
			},
		},
	})
	if err := atomicFile(filepath.Join(spool, upstream.ID, "result.json"), upstreamReceipt); err != nil {
		t.Fatal(err)
	}
	upJob := job{owner: user.owner, target: upstream.ID, kind: "run", attempt: 1}
	if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, upstream.ID).Scan(&upJob.id, &upJob.lease); err != nil {
		t.Fatal(err)
	}
	if err := a.execute(ctx, upJob); err != nil {
		t.Fatal(err)
	}
	if err := a.finishJob(ctx, upJob, nil); err != nil {
		t.Fatal(err)
	}
	rawUpReq, err := os.ReadFile(filepath.Join(spool, upstream.ID, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	var upReqMap map[string]any
	if err := json.Unmarshal(rawUpReq, &upReqMap); err != nil {
		t.Fatal(err)
	}
	if _, hasArtifact := upReqMap["artifact"]; hasArtifact {
		t.Fatalf("expected coding.run without upstream sourceRunId to omit artifact field, got %s", string(rawUpReq))
	}

	// 3. Downstream coding.run seals the reviewed upstream artifact digest and passes it on dispatch.
	var downstream struct{ ID, Hash, State string }
	user.call("POST", "runs", map[string]any{
		"tool":      "coding.run",
		"parentRun": upstream.ID,
		"payload":   action{Repository: repo, Agent: "codex", Intent: "review", Prompt: "Verify the patch"},
	}, 201, &downstream)
	var downDetail struct{ Payload action }
	user.call("GET", "runs/"+downstream.ID, nil, 200, &downDetail)
	if downDetail.Payload.SourceRunID != upstream.ID || downDetail.Payload.ArtifactDigest != patchDigest ||
		downDetail.Payload.ArtifactBytes != len(samplePatch) || !strings.Contains(downDetail.Payload.ProjectContext, patchDigest[:12]) {
		t.Fatalf("downstream coding.run did not seal upstream artifact digest: %+v", downDetail.Payload)
	}
	user.call("POST", "runs/"+downstream.ID+"/approve", map[string]string{"hash": downstream.Hash}, 200, nil)
	if err := os.MkdirAll(filepath.Join(spool, downstream.ID), 0700); err != nil {
		t.Fatal(err)
	}
	downReceipt, _ := json.Marshal(map[string]any{
		"status": "observed",
		"result": map[string]any{
			"provider": "codex", "model": "fixture-codex", "base": base,
			"summary": "Reviewed upstream patch cleanly.", "diff": "",
		},
	})
	if err := atomicFile(filepath.Join(spool, downstream.ID, "result.json"), downReceipt); err != nil {
		t.Fatal(err)
	}
	downJob := job{owner: user.owner, target: downstream.ID, kind: "run", attempt: 1}
	if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, downstream.ID).Scan(&downJob.id, &downJob.lease); err != nil {
		t.Fatal(err)
	}
	if err := a.execute(ctx, downJob); err != nil {
		t.Fatal(err)
	}
	if err := a.finishJob(ctx, downJob, nil); err != nil {
		t.Fatal(err)
	}
	rawDownReq, err := os.ReadFile(filepath.Join(spool, downstream.ID, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	var downReq struct {
		Artifact struct {
			SourceRunID, Digest, Patch string
			Bytes                      int
		}
	}
	if err := json.Unmarshal(rawDownReq, &downReq); err != nil ||
		downReq.Artifact.SourceRunID != upstream.ID || downReq.Artifact.Digest != patchDigest || downReq.Artifact.Patch != samplePatch {
		t.Fatalf("dispatched downstream request did not include sealed artifact: %s", string(rawDownReq))
	}

	// 4. Preview & create coding.apply; verify base-drift check and manual-approval enforcement even under Full policy.
	other.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": upstream.ID, "preview": true, "payload": action{}}, 404, nil)
	var preview struct {
		Tool    string
		Payload action
	}
	user.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": upstream.ID, "preview": true, "payload": action{}}, 200, &preview)
	if preview.Tool != "coding.apply" || preview.Payload.ArtifactDigest != patchDigest || preview.Payload.Base != base {
		t.Fatalf("unexpected coding.apply preview: %+v", preview)
	}
	publishRegistry(driftedHead)
	user.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": upstream.ID, "payload": action{}}, 409, nil)
	publishRegistry(base)

	// Even under full approval policy, coding.apply stays in manual approval.
	cfg := defaults()
	cfg.ApprovalPolicy = "full"
	user.call("PATCH", "settings", cfg, 200, nil)
	var applyRun struct {
		ID, Hash, State string
		AutoApproved    bool `json:"autoApproved"`
	}
	user.call("POST", "runs", map[string]any{"tool": "coding.apply", "parentRun": upstream.ID, "payload": action{}}, 201, &applyRun)
	if applyRun.State != "approval" || applyRun.AutoApproved {
		t.Fatalf("coding.apply must require explicit manual approval, got %+v", applyRun)
	}
	user.call("POST", "runs/"+applyRun.ID+"/approve", map[string]string{"hash": "wrong"}, 409, nil)
	user.call("POST", "runs/"+applyRun.ID+"/approve", map[string]string{"hash": applyRun.Hash}, 200, nil)

	// Tampered apply receipt stays uncertain and must not record Memory.
	if err := os.MkdirAll(filepath.Join(spool, applyRun.ID), 0700); err != nil {
		t.Fatal(err)
	}
	badApplyReceipt, _ := json.Marshal(map[string]any{
		"status": "verified",
		"result": map[string]any{
			"repository": repo, "base": base, "sourceRunId": upstream.ID,
			"artifactDigest": strings.Repeat("a", 64), "artifactBytes": len(samplePatch), "diffVerified": true,
		},
	})
	if err := atomicFile(filepath.Join(spool, applyRun.ID, "result.json"), badApplyReceipt); err != nil {
		t.Fatal(err)
	}
	if _, state, err := readCodingApplyReceipt(filepath.Join(spool, applyRun.ID), runRecord{
		ID: applyRun.ID, Payload: preview.Payload,
	}); err != nil || state != "uncertain" {
		t.Fatalf("tampered apply receipt should remain uncertain, got state=%q err=%v", state, err)
	}

	// Valid runner receipt transitions coding.apply to verified and writes verified outcome + test refs into Memory.
	goodApplyReceipt, _ := json.Marshal(map[string]any{
		"status": "verified",
		"result": map[string]any{
			"repository": repo, "base": base, "head": base, "sourceRunId": upstream.ID,
			"artifactDigest": patchDigest, "artifactBytes": len(samplePatch),
			"files": []string{"app.go"}, "tests": []string{"go test ./...: passed"},
			"diffVerified": true, "verification": "Applied cleanly",
		},
	})
	if err := atomicFile(filepath.Join(spool, applyRun.ID, "result.json"), goodApplyReceipt); err != nil {
		t.Fatal(err)
	}
	applyJob := job{owner: user.owner, target: applyRun.ID, kind: "run", attempt: 1}
	if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(),lease_until=now()+interval '1 minute'
 WHERE owner=$1 AND target=$2 AND active RETURNING id,lease_token`, user.owner, applyRun.ID).Scan(&applyJob.id, &applyJob.lease); err != nil {
		t.Fatal(err)
	}
	if err := a.execute(ctx, applyJob); err != nil {
		t.Fatal(err)
	}
	if err := a.finishJob(ctx, applyJob, nil); err != nil {
		t.Fatal(err)
	}
	var finalDetail struct {
		State   string
		Outcome map[string]any
	}
	user.call("GET", "runs/"+applyRun.ID, nil, 200, &finalDetail)
	if finalDetail.State != "verified" || finalDetail.Outcome["diffVerified"] != true {
		t.Fatalf("expected verified coding.apply receipt, got %+v", finalDetail)
	}
	var memoryCount int
	var memoryBody string
	if err := a.db.QueryRow(ctx, `SELECT count(*),coalesce(max(s.body),'') FROM sources s
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id)
 JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity)
 WHERE s.owner=$1 AND s.remote_id=$2 AND x.relationship='confirmed' AND e.identifier=$3`,
		user.owner, "coding-apply:"+applyRun.ID, repo).Scan(&memoryCount, &memoryBody); err != nil {
		t.Fatal(err)
	}
	if memoryCount != 1 || !strings.Contains(memoryBody, patchDigest) || !strings.Contains(memoryBody, "go test ./...: passed") {
		t.Fatalf("expected verified integration memory linked to repo with digest and test refs, got count=%d body=%q", memoryCount, memoryBody)
	}

	// 5. Mode-only and binary patches populate manifest files and pass sealedCodingApplySnapshot.
	modePatch := "diff --git a/baseline/script.sh b/workspace/script.sh\nold mode 100644\nnew mode 100755\n"
	modeArt, _, err := verifyCodingOutcomeArtifact(upstream.ID, repo, base, map[string]any{
		"diff": modePatch,
		"artifact": map[string]any{
			"kind": "patch", "runId": upstream.ID, "repository": repo, "base": base,
			"status": "ready", "digest": digest([]byte(modePatch)), "bytes": len(modePatch), "files": []string{},
		},
	})
	if err != nil || len(modeArt.Files) != 1 || modeArt.Files[0] != "script.sh" {
		t.Fatalf("expected mode-only patch files to populate manifest, got art=%+v err=%v", modeArt, err)
	}
	if !sealedCodingApplySnapshot(action{
		Repository: repo, SourceRunID: upstream.ID, Base: base,
		ArtifactDigest: modeArt.Digest, ArtifactBytes: modeArt.Bytes, ArtifactFiles: modeArt.Files,
	}) {
		t.Fatalf("expected mode-only coding.apply snapshot to pass sealing check")
	}

	quotedPatch := "diff --git \"a/baseline/caf\\303\\251.txt\" \"b/workspace/caf\\303\\251.txt\"\n--- \"a/baseline/caf\\303\\251.txt\"\n+++ \"b/workspace/caf\\303\\251.txt\"\n@@ -1 +1 @@\n-old\n+new\n"
	quotedArt, _, err := verifyCodingOutcomeArtifact(upstream.ID, repo, base, map[string]any{
		"diff": quotedPatch,
		"artifact": map[string]any{
			"kind": "patch", "runId": upstream.ID, "repository": repo, "base": base,
			"status": "ready", "digest": digest([]byte(quotedPatch)), "bytes": len(quotedPatch), "files": []string{},
		},
	})
	if err != nil || len(quotedArt.Files) != 1 || quotedArt.Files[0] != "café.txt" {
		t.Fatalf("expected quoted UTF-8 patch path to decode cleanly, got art=%+v err=%v", quotedArt, err)
	}

	var manyLines []string
	for i := range 305 {
		manyLines = append(manyLines, fmt.Sprintf("diff --git a/baseline/foo b/f%d.txt b/workspace/foo b/f%d.txt\nold mode 100644\nnew mode 100755", i, i))
	}
	manyPatch := strings.Join(manyLines, "\n") + "\n"
	manyArt, _, err := verifyCodingOutcomeArtifact(upstream.ID, repo, base, map[string]any{
		"diff": manyPatch,
		"artifact": map[string]any{
			"kind": "patch", "runId": upstream.ID, "repository": repo, "base": base,
			"status": "ready", "digest": digest([]byte(manyPatch)), "bytes": len(manyPatch), "files": []string{},
		},
	})
	if err != nil || len(manyArt.Files) != 305 || manyArt.Files[304] != "foo b/f304.txt" {
		t.Fatalf("expected 305-file patch with ' b/' in path to preserve every file, got len=%d err=%v", len(manyArt.Files), err)
	}
}
