package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

type job struct {
	id, owner, kind, target, lease string
	attempt                        int
	generation                     int64
}

func (a *app) worker(ctx context.Context) {
	var group sync.WaitGroup
	for i := 0; i < 3; i++ {
		group.Go(func() {
			timer := time.NewTicker(time.Second)
			defer timer.Stop()
			for ctx.Err() == nil {
				if err := a.workOne(ctx); err != nil && !errors.Is(err, context.Canceled) {
					slog.Error("worker iteration failed", "error", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
				}
			}
		})
	}
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		if err := a.schedule(ctx); err != nil && ctx.Err() == nil {
			slog.Error("worker schedule failed", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	group.Wait()
}

func (a *app) schedule(ctx context.Context) error {
	_, err := a.db.Exec(ctx, `INSERT INTO jobs(owner,kind,target) SELECT owner,'sync',id FROM connections
 WHERE provider<>'demo' AND status='connected' AND next_sync<=now() LIMIT 100 ON CONFLICT DO NOTHING;
 INSERT INTO jobs(owner,kind,target) SELECT id,'retention',id FROM users WHERE retention_check_at<=now()
 ORDER BY retention_check_at LIMIT 50 ON CONFLICT DO NOTHING;
 INSERT INTO jobs(owner,kind,target) SELECT owner,'proactive',owner FROM proactive_monitor
 WHERE config->>'enabled'='true' AND next_scan<=now() ORDER BY next_scan LIMIT 50 ON CONFLICT DO NOTHING;
 WITH expired_workflows AS MATERIALIZED (
 SELECT owner,id FROM workflows WHERE approved_at IS NULL AND cancelled_at IS NULL AND expires_at<=now()
 AND EXISTS(SELECT 1 FROM runs WHERE (runs.owner,runs.workflow)=(workflows.owner,workflows.id) AND state='approval')
 ORDER BY expires_at,id LIMIT 100 FOR UPDATE SKIP LOCKED
 ), expired_runs AS (
 UPDATE runs SET state='expired' WHERE state='approval'
 AND (workflow IS NULL AND execute_until<=now() OR EXISTS(SELECT 1 FROM expired_workflows w WHERE (w.owner,w.id)=(runs.owner,runs.workflow)))
 RETURNING owner,id
 ) INSERT INTO run_events(owner,run,stage,data)
 SELECT owner,id,'expired','{"reason":"Approval expired"}'::jsonb FROM expired_runs;
 UPDATE imports SET raw=NULL,raw_expires=NULL WHERE raw_expires<=now();
 DELETE FROM imports WHERE status='preview' AND created_at<now()-interval '24 hours';
 DELETE FROM oauth_states WHERE expires_at<now();
 DELETE FROM sessions WHERE expires_at<now();`)
	if err != nil {
		return err
	}
	return a.removeConsumedCodingFiles(ctx)
}

func (a *app) workOne(ctx context.Context) error {
	var j job
	err := a.db.QueryRow(ctx, `WITH ready AS(SELECT id FROM jobs WHERE active AND available_at<=now() AND (lease_until IS NULL OR lease_until<=now())
 ORDER BY CASE WHEN kind='run' THEN 0 ELSE 1 END,available_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE jobs SET lease_until=now()+interval '30 seconds',lease_token=gen_random_uuid(),attempts=attempts+1 FROM ready WHERE jobs.id=ready.id
 RETURNING jobs.id,jobs.owner,jobs.kind,jobs.target,jobs.lease_token,jobs.attempts,jobs.generation`).Scan(&j.id, &j.owner, &j.kind, &j.target, &j.lease, &j.attempt, &j.generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	jobCtx, cancel := context.WithTimeout(ctx, 32*time.Minute)
	defer cancel()
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		t := time.NewTicker(8 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ended:
				return
			case <-jobCtx.Done():
				return
			case <-t.C:
				tag, err := a.db.Exec(jobCtx, `UPDATE jobs SET lease_until=now()+interval '30 seconds' WHERE id=$1 AND lease_token=$2 AND active AND lease_until>now()`, j.id, j.lease)
				if err != nil || tag.RowsAffected() != 1 {
					cancel()
					return
				}
			}
		}
	}()
	switch j.kind {
	case "sync":
		limit, stop := context.WithTimeout(jobCtx, 4*time.Minute)
		err = a.syncConnection(limit, j)
		stop()
	case "embed":
		err = a.embedConnection(jobCtx, j)
	case "run":
		err = a.execute(jobCtx, j)
	case "retention":
		err = a.enforceRetention(jobCtx, j)
	case "import":
		err = a.workImport(jobCtx, j)
	case "proactive":
		err = a.scanProactive(jobCtx, j)
	default:
		err = errors.New("unknown job kind")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return a.finishJob(ctx, j, err)
}
func (a *app) finishJob(ctx context.Context, j job, cause error) error {
	continuing := errors.Is(cause, continueImport) || errors.Is(cause, continueEmbedding)
	retry := continuing || cause != nil && j.attempt < 5
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if j.kind == "import" || j.kind == "embed" || (j.kind == "run" && !retry && cause != nil) {
		if err = lockOwner(ctx, tx, j.owner); err != nil {
			return err
		}
	}

	delay := time.Duration(1<<min(8, j.attempt))*time.Second + time.Duration(rand.IntN(800))*time.Millisecond
	var upstream upstreamError
	if errors.As(cause, &upstream) && time.Until(upstream.retryAt) > delay {
		delay = min(24*time.Hour, time.Until(upstream.retryAt))
	}
	message := ""
	if cause != nil && j.kind == "import" {
		message = "Import processing attempt failed"
		var databaseError interface{ SQLState() string }
		if errors.As(cause, &databaseError) {
			message += " (database " + databaseError.SQLState() + ")"
		}
	} else if cause != nil {
		message = truncate(cause.Error(), 300)
	}
	if continuing {
		delay, message = 0, ""
	}
	if cause != nil && !continuing {
		if retry {
			slog.Warn("worker job retrying", "kind", j.kind, "attempt", j.attempt, "delay_ms", delay.Milliseconds(), "error", redactDiagnosticsText(cause.Error()))
		} else {
			slog.Error("worker job failed", "kind", j.kind, "attempt", j.attempt, "error", redactDiagnosticsText(cause.Error()))
		}
	}
	var jobID string
	err = tx.QueryRow(ctx, `UPDATE jobs
 SET active=CASE WHEN generation<>$7 THEN true ELSE $3 END,
     lease_token=NULL,
     lease_until=NULL,
     available_at=CASE WHEN generation<>$7 THEN now() ELSE now()+$4*interval '1 millisecond' END,
     error=CASE WHEN generation<>$7 THEN '' ELSE $5 END,
     attempts=CASE WHEN generation<>$7 OR $6 THEN 0 ELSE attempts END
 WHERE id=$1 AND lease_token=$2 RETURNING id`, j.id, j.lease, retry, delay.Milliseconds(), message, continuing, j.generation).Scan(&jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if j.kind == "import" && !retry && cause != nil {
		if _, err = tx.Exec(ctx, `WITH failed AS(UPDATE imports SET status='failed',error='Processing failed after retries. Previously indexed content was retained.',completed_at=now()
 WHERE owner=$1 AND id=$2 AND status IN('queued','running') RETURNING id)
 INSERT INTO audit(owner,event) SELECT $1,'Import failed • '||id FROM failed`, j.owner, j.target); err != nil {
			return err
		}
	}
	if j.kind == "sync" && cause != nil {
		if _, err = tx.Exec(ctx, `UPDATE connections SET error=$3,sync_warning='',next_sync=greatest(now()+interval '20 minutes',now()+$4*interval '1 millisecond')
  WHERE owner=$1 AND id=$2 AND status='connected'`, j.owner, j.target, message, delay.Milliseconds()); err != nil {
			return err
		}
	}
	if j.kind == "retention" && !retry && cause != nil {
		if _, err = tx.Exec(ctx, `UPDATE users SET retention_check_at=now()+interval '30 minutes' WHERE id=$1`, j.owner); err != nil {
			return err
		}
	}
	if j.kind == "proactive" && !retry && cause != nil {
		if _, err = tx.Exec(ctx, `UPDATE proactive_monitor SET next_scan=now()+interval '30 minutes' WHERE owner=$1`, j.owner); err != nil {
			return err
		}
	}
	if j.kind == "run" && !retry && cause != nil {
		var state, reason, workflowID string
		err = tx.QueryRow(ctx, `UPDATE runs SET state=CASE WHEN state='queued' THEN 'failed' ELSE 'uncertain' END,
 outcome=jsonb_build_object('error',CASE WHEN state='cancelled' THEN 'Runner did not confirm that the sandbox stopped'
 ELSE 'Worker could not finalize the execution' END)
 WHERE owner=$1 AND id=$2 AND (state IN('executing','queued')
 OR state='cancelled' AND tool='coding.run' AND started_at IS NOT NULL AND outcome='{}'::jsonb)
 RETURNING state,outcome->>'error',coalesce(workflow::text,'')`, j.owner, j.target).Scan(&state, &reason, &workflowID)
		if err == nil {
			err = event(ctx, tx, j.owner, j.target, state, map[string]string{"reason": reason})
		}
		if err == nil && workflowID != "" && state == "failed" {
			err = a.propagateWorkflowStop(ctx, tx, runRecord{ID: j.target, Owner: j.owner, Workflow: workflowID}, state)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (a *app) syncConnection(ctx context.Context, j job) error {
	c, err := a.loadConnection(ctx, j.owner, j.target)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && c.Status != "connected" {
		return nil
	}
	if err != nil {
		return err
	}
	connector := a.connector(c.Provider)
	if connector == nil {
		return errors.New("provider not configured")
	}
	p, err := a.loadSettings(ctx, j.owner)
	if err != nil {
		return err
	}
	var tok string
	if c.Provider != "files" {
		tok, err = a.access(ctx, c)
		if err != nil {
			return err
		}
	}
	b, err := connector.sync(ctx, c, tok)
	if err != nil {
		return err
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, j.owner); err != nil {
		return err
	}
	var allowed, busy, firstSync bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE id=$1 AND lease_token=$2 AND active AND lease_until>now()) AND EXISTS
 (SELECT 1 FROM connections WHERE owner=$3 AND id=$4 AND status='connected'),
 EXISTS (SELECT 1 FROM runs r JOIN sources s ON (s.owner,s.id)=(r.owner,r.source)
         WHERE r.owner=$3 AND s.connection=$4 AND r.state='executing'),
 coalesce((SELECT last_sync IS NULL FROM connections WHERE owner=$3 AND id=$4),false)`, j.id, j.lease, j.owner, j.target).Scan(&allowed, &busy, &firstSync)
	if err != nil || !allowed {
		return err
	}
	if busy {
		return errors.New("Sync is waiting for an action using its source evidence")
	}
	for _, item := range b.Reset {
		// A complete Calendar resync keeps existing evidence identities for returned events.
		current := []string{}
		if c.Provider == "calendar" {
			for _, s := range b.Sources {
				if s.Meta.Calendar == item && !s.Deleted {
					current = append(current, s.ID)
				}
			}
		}
		if _, err = tx.Exec(ctx, `DELETE FROM sources WHERE owner=$1 AND connection=$2 AND NOT suppressed
 AND (metadata->>'Repository'=$3 OR metadata->>'Calendar'=$3) AND NOT(remote_id=ANY($4))`, j.owner, j.target, item, current); err != nil {
			return err
		}
	}
	for _, s := range b.Sources {
		if err = ingestSyncedSource(ctx, tx, j.owner, j.target, c.Provider, c.Config, p, s); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM sources WHERE owner=$1 AND connection=$2 AND occurred_at<$3 AND NOT suppressed AND kind<>'local_file'`, j.owner, j.target, time.Now().AddDate(0, 0, -p.RetentionDays)); err != nil {
		return err
	}
	if err = prune(ctx, tx, j.owner); err != nil {
		return err
	}
	raw, _ := json.Marshal(b.Cursor)
	nextSync := p.SyncMinutes * 60
	if b.More {
		nextSync = 5
		if c.Provider == "gmail" {
			// A 60-message backfill page can consume 3,600 quota units.
			nextSync = int(gmailQuotaWindow / time.Second)
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE connections SET cursor=$3,last_sync=now(),next_sync=now()+$4*interval '1 second',error='',sync_warning=$5 WHERE owner=$1 AND id=$2`,
		j.owner, j.target, raw, nextSync, b.Warning); err != nil {
		return err
	}
	if err = updateWorkflowSyncReceipts(ctx, tx, c, raw); err != nil {
		return err
	}
	if p.EmbeddingModel != "" && (len(b.Sources) > 0 || len(b.Reset) > 0 || firstSync) {
		if err = enqueueConnectionEmbedJobTx(ctx, tx, j.owner, j.target); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (a *app) execute(ctx context.Context, j job) error {
	r := runRecord{Owner: j.owner, ID: j.target}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, j.owner); err != nil {
		return err
	}
	var raw []byte
	var started *time.Time
	err = tx.QueryRow(ctx, `SELECT coalesce(task::text,''),coalesce(connection::text,''),tool,payload,payload_hash,state,provider_ref,execute_until,started_at,coalesce(workflow::text,''),reviewed_account,tool IN('coding.run','coding.apply') AND workflow_retries>0
 FROM runs WHERE owner=$1 AND id=$2 AND EXISTS (
 SELECT 1 FROM jobs WHERE id=$3 AND lease_token=$4 AND active AND lease_until>now()
 ) FOR UPDATE`, j.owner, j.target, j.id, j.lease).Scan(&r.Task, &r.Connection, &r.Tool, &raw, &r.Hash, &r.State, &r.Ref, &r.Expires, &started, &r.Workflow, &r.ReviewedAccount, &r.CheckCodingReceipt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if started != nil {
		r.Started = *started
	}
	if r.State != "queued" && r.State != "executing" && !(r.State == "cancelled" && (r.Tool == "coding.run" || r.Tool == "coding.apply")) {
		return nil
	}
	recovering := r.State == "executing" || r.State == "cancelled"
	if r.Workflow != "" {
		allowed, err := workflowRunPermission(ctx, tx, r, recovering)
		if err != nil || !allowed {
			state := stageFor(recovering)
			if _, err = tx.Exec(ctx, `UPDATE runs SET state=$3, outcome='{"error":"Workflow approval or evidence changed","retryable":false}' WHERE owner=$1 AND id=$2`, r.Owner, r.ID, state); err != nil {
				return err
			}
			if err = event(ctx, tx, r.Owner, r.ID, state, map[string]string{"reason": "Workflow approval or evidence changed"}); err != nil {
				return err
			}
			if state == "failed" {
				if err = a.propagateWorkflowStop(ctx, tx, r, state); err != nil {
					return err
				}
			}
			return tx.Commit(ctx)
		}
	}
	if err = json.Unmarshal(raw, &r.Payload); err != nil {
		return err
	}
	checked, err := actionHash(raw, r.Payload)
	if err != nil || checked != r.Hash {
		return errors.New("approved action checksum mismatch")
	}
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM run_events e JOIN runs first ON (first.owner,first.id)=(e.owner,e.run)
 WHERE e.owner=$1 AND e.stage='queued' AND e.data->>'actor'='policy'
 AND (e.run=$2 OR first.workflow=nullif($3,'')::uuid))`, r.Owner, r.ID, r.Workflow).Scan(&r.Automatic)
	if err != nil {
		return err
	}
	if !recovering {
		if isComputerUseTool(r.Tool) {
			const reason = "Browser and desktop automation tools are disabled by the computer-use security gate"
			if _, err = tx.Exec(ctx, `UPDATE runs SET state='failed',outcome=jsonb_build_object('error',$3::text,'retryable',false) WHERE owner=$1 AND id=$2`, r.Owner, r.ID, reason); err != nil {
				return err
			}
			if err = event(ctx, tx, r.Owner, r.ID, "failed", map[string]string{"reason": reason}); err != nil {
				return err
			}
			if r.Workflow != "" {
				if err = a.propagateWorkflowStop(ctx, tx, r, "failed"); err != nil {
					return err
				}
			}
			return tx.Commit(ctx)
		}
		if r.Automatic {
			policy, err := currentApprovalPolicy(ctx, tx, r.Owner)
			if err != nil {
				return err
			}
			if !policyAllowsStep(policy, r.Tool) {
				const reason = "Approval policy changed before execution"
				if _, err = tx.Exec(ctx, `UPDATE runs SET state='failed',outcome=jsonb_build_object('error',$3::text,'retryable',false) WHERE owner=$1 AND id=$2`, r.Owner, r.ID, reason); err != nil {
					return err
				}
				if err = event(ctx, tx, r.Owner, r.ID, "failed", map[string]string{"reason": reason}); err != nil {
					return err
				}
				if r.Workflow != "" {
					if err = a.propagateWorkflowStop(ctx, tx, r, "failed"); err != nil {
						return err
					}
				}
				return tx.Commit(ctx)
			}
		}
		if !r.Expires.After(time.Now()) {
			if r.Workflow != "" {
				if err = expireWorkflowSteps(ctx, tx, r, r.ID); err != nil {
					return err
				}
				return tx.Commit(ctx)
			}
			if _, err = tx.Exec(ctx, `UPDATE runs SET state='expired' WHERE owner=$1 AND id=$2`, r.Owner, r.ID); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		if err = tx.QueryRow(ctx, `UPDATE runs SET state='executing',started_at=now() WHERE owner=$1 AND id=$2 RETURNING started_at`, r.Owner, r.ID).Scan(&r.Started); err != nil {
			return err
		}
		if err = event(ctx, tx, r.Owner, r.ID, "executing", map[string]string{"tool": r.Tool}); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if fileActionKind(r.Tool) {
		return a.executeFileRun(ctx, j, r)
	}
	var c connection
	if r.Connection != "" {
		c, err = a.loadConnection(ctx, r.Owner, r.Connection)
		if err != nil {
			return err
		}
	}
	if r.ReviewedAccount != "" && c.Account != r.ReviewedAccount {
		return a.finishRun(ctx, j, r, stageFor(recovering), effect{result: map[string]any{"error": "The connected account changed"}})
	}

	if r.Tool == "coding.run" {
		if r.CheckCodingReceipt {
			return a.checkCodingSpoolReceipt(ctx, j, r, readCodingReceipt, "No final runner receipt is available")
		}
		if c.Provider == "demo" {
			result := effect{ref: "demo-" + r.ID, result: map[string]any{"verification": "Synthetic agent fixture ran locally", "files": []string{"retry.go"}, "tests": []string{"fixture unit suite: passed"}, "diff": "diff --git a/retry.go b/retry.go\n--- a/retry.go\n+++ b/retry.go\n@@ -1 +1 @@\n-const retrySeconds = 60\n+const retrySeconds = 5\n", "summary": "Synthetic retry-delay proposal. Review is required."}}
			if r.Payload.Intent != "coding" {
				delete(result.result, "diff")
				delete(result.result, "files")
				result.result["summary"] = "Synthetic review completed. Check timeout handling before merging."
			}
			return a.finishRun(ctx, j, r, "observed", result)
		}
		result, state, err := a.executeCoding(ctx, j, r)
		if err != nil || state == "" {
			return err
		}
		return a.finishRun(ctx, j, r, state, result)
	}
	if r.Tool == "coding.apply" {
		if r.CheckCodingReceipt {
			return a.checkCodingSpoolReceipt(ctx, j, r, readCodingApplyReceipt, "No final patch apply receipt is available")
		}
		if c.Provider == "demo" {
			_, _, _, art, tests, err := a.loadVerifiedCodingArtifact(ctx, r.Owner, r.Payload.SourceRunID, r.Payload.Repository)
			if err != nil || art.Digest != r.Payload.ArtifactDigest || art.Bytes != r.Payload.ArtifactBytes {
				return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": "Demo patch artifact failed verification"}})
			}
			return a.finishRun(ctx, j, r, "verified", effect{ref: "demo-apply-" + r.ID, result: map[string]any{
				"repository": r.Payload.Repository, "base": r.Payload.Base, "sourceRunId": r.Payload.SourceRunID,
				"artifactDigest": art.Digest, "artifactBytes": art.Bytes, "files": art.Files, "tests": tests,
				"diffVerified": true, "simulation": true, "verification": "Demo patch verified and integrated.",
			}})
		}
		result, state, err := a.executeCodingApply(ctx, j, r)
		if err != nil || state == "" {
			return err
		}
		return a.finishRun(ctx, j, r, state, result)
	}
	if r.Tool == "task.update" {
		return a.finishRun(ctx, j, r, "verified", effect{result: map[string]any{"verification": "Local task status updated", "reason": r.Payload.Body}})
	}
	if r.Tool == "settings.update" {
		if r.Payload.Settings == nil || !validateAction(r.Tool, r.Payload) {
			return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": "Approved settings update is invalid"}})
		}
		updated, err := a.applySettingsAction(ctx, r.Owner, *r.Payload.Settings)
		if err != nil {
			return err
		}
		return a.finishRun(ctx, j, r, "verified", effect{result: map[string]any{"verification": "Persisted updated settings", "settings": updated}})
	}
	if c.Provider == "demo" {
		return a.finishRun(ctx, j, r, "verified", effect{ref: "demo-" + r.ID, result: map[string]any{"verification": "Verified the synthetic receipt locally", "simulation": true}})
	}
	providerAllowed := providerRunAllowed(r.Tool, c, r.Payload)
	githubAction := c.Provider == "github" && toolRegistry[r.Tool].Provider == "github"
	if githubAction && recovering {
		providerAllowed = r.ReviewedAccount != "" && githubRecoveryCandidate(c, r.Payload)
	}
	if !providerAllowed {
		return a.finishRun(ctx, j, r, stageFor(recovering), effect{result: map[string]any{"error": "Provider permissions changed"}})
	}
	callCtx, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	tok, err := a.access(callCtx, c)
	if err != nil {
		return a.finishRun(ctx, j, r, stageFor(recovering), effect{result: map[string]any{"error": "Provider authorization failed"}})
	}
	if !recovering {
		if !validateAction(r.Tool, r.Payload) {
			return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": "Approved action is no longer valid"}})
		}
		if githubAction {
			if _, err := a.githubRecoveryRepository(callCtx, c, tok, r.Payload, false); err != nil {
				return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{
					"error": "The reviewed GitHub repository is unavailable. Check Connections and prepare a new action.", "retryable": false,
				}})
			}
		}
		if r.Tool == "calendar.create" || r.Tool == "calendar.update" {
			exclude := ""
			if r.Tool == "calendar.update" {
				exclude = r.Payload.Calendar + ":" + r.Payload.EventID
				userCfg, cfgErr := a.loadSettings(callCtx, r.Owner)
				if cfgErr != nil {
					userCfg = defaults()
				}
				current, err := a.resolveCalendarEvent(callCtx, c, userCfg, action{Calendar: r.Payload.Calendar, EventID: r.Payload.EventID}, false, false)
				if err != nil {
					return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": err.Error()}})
				}
				if r.Payload.Expected != "" && calendarSnapshotHash(current) != r.Payload.Expected {
					return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": "Calendar event changed after approval", "retryable": false}})
				}
			}
			if err = a.checkAvailabilityExclude(callCtx, c, r.Payload, exclude); err != nil {
				return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": err.Error()}})
			}
		}
		if r.Tool == "github.issue.update" && r.Payload.Expected != "" {
			var current gitIssue
			if err := a.githubActionRequest(callCtx, tok, "GET", githubActionIssues(r.Payload)+"/"+r.Payload.Number, nil, &current); err != nil {
				return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": "Could not verify the target GitHub issue"}})
			}
			if !isGitHubIssueTarget(current, r.Payload.Number) || issueSnapshotHash(current) != r.Payload.Expected {
				return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": "GitHub issue changed after approval", "retryable": false}})
			}
		}
		receipt, writeErr := a.writeEffectWithApproval(callCtx, c, tok, r)
		if errors.Is(writeErr, errAutomaticApprovalChanged) {
			return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": writeErr.Error(), "retryable": false}})
		}
		if r.Workflow != "" {
			if err = a.workflowSubmitted(ctx, j, r, receipt.ref, writeErr == nil && receipt.ref != ""); err != nil {
				return err
			}
		}
		if receipt.ref != "" {
			r.Ref = receipt.ref
			if _, err = a.db.Exec(ctx, `UPDATE runs SET provider_ref=$3 WHERE owner=$1 AND id=$2 AND state='executing'`, r.Owner, r.ID, r.Ref); err != nil {
				return err
			}
		}
		if isHTTP(writeErr, 400) || isHTTP(writeErr, 401) || isHTTP(writeErr, 403) && !rateLimited(writeErr) || isHTTP(writeErr, 404) || isHTTP(writeErr, 422) {
			return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{"error": writeErr.Error()}})
		}
	}
	var verified effect
	if githubAction {
		var repository string
		repository, err = a.githubRecoveryRepository(callCtx, c, tok, r.Payload, true)
		if err == nil {
			r.Payload.Repository = repository
		}
	}
	if err == nil {
		verified, err = a.reconcile(callCtx, c, tok, r)
	}
	if err == nil {
		return a.finishRun(ctx, j, r, "verified", verified)
	}
	if j.attempt < 4 {
		return fmt.Errorf("provider verification pending: %w", err)
	}
	return a.finishRun(ctx, j, r, "uncertain", effect{ref: r.Ref, result: map[string]any{"error": "Provider outcome is uncertain. Check the original account before making another request."}})
}

var errAutomaticApprovalChanged = errors.New("Approval policy changed before execution")

func (a *app) checkCodingSpoolReceipt(ctx context.Context, j job, r runRecord, readReceipt func(string, runRecord) (effect, string, error), missingMsg string) error {
	if !codingRecoveryAllowed(r.Owner, r.Payload) {
		return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{"error": "The configured runner or repository is unavailable"}})
	}
	result, state, err := readReceipt(filepath.Join(codingSpool(), r.ID), r)
	if errors.Is(err, os.ErrNotExist) {
		return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{"error": missingMsg}})
	}
	if err != nil {
		return err
	}
	return a.finishRun(ctx, j, r, state, result)
}

func (a *app) writeEffectWithApproval(ctx context.Context, c connection, tok string, r runRecord) (effect, error) {
	if !r.Automatic {
		return a.writeEffect(ctx, c, tok, r)
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return effect{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if err := lockOwner(ctx, tx, r.Owner); err != nil {
		return effect{}, err
	}
	policy, err := currentApprovalPolicy(ctx, tx, r.Owner)
	if err != nil {
		return effect{}, err
	}
	if !policyAllowsStep(policy, r.Tool) {
		return effect{}, errAutomaticApprovalChanged
	}
	// Serialize a settings downgrade with the provider write itself.
	return a.writeEffect(ctx, c, tok, r)
}

func stageFor(recovering bool) string {
	if recovering {
		return "uncertain"
	}
	return "failed"
}
func (a *app) finishRun(ctx context.Context, j job, r runRecord, state string, result effect) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, r.Owner); err != nil {
		return err
	}
	if r.Automatic && r.Tool == "task.update" && state == "verified" {
		policy, err := currentApprovalPolicy(ctx, tx, r.Owner)
		if err != nil {
			return err
		}
		if !policyAllowsStep(policy, r.Tool) {
			state = "failed"
			result = effect{result: map[string]any{"error": errAutomaticApprovalChanged.Error(), "retryable": false}}
		}
	}
	if err = a.finalizeRun(ctx, tx, j, r, state, result); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *app) finalizeRun(ctx context.Context, tx pgx.Tx, j job, r runRecord, state string, result effect) error {
	raw, _ := json.Marshal(result.result)
	err := tx.QueryRow(ctx, `UPDATE runs SET state=CASE WHEN state='cancelled' AND $3<>'uncertain' THEN state ELSE $3 END,
 provider_ref=CASE WHEN $4='' THEN provider_ref ELSE $4 END,outcome=$5
 WHERE owner=$1 AND id=$2 AND (state='executing' OR state='cancelled' AND tool IN('coding.run','coding.apply'))
 AND EXISTS(SELECT 1 FROM jobs WHERE id=$6 AND lease_token=$7 AND active)
 RETURNING state`, r.Owner, r.ID, state, result.ref, raw, j.id, j.lease).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = event(ctx, tx, r.Owner, r.ID, state, map[string]string{"receipt": result.ref}); err != nil {
		return err
	}
	if state == "verified" && result.synced != nil && r.Connection != "" {
		if err = a.reconcileVerifiedReceiptMemory(ctx, tx, r, *result.synced); err != nil {
			return err
		}
	}
	if r.Workflow != "" && (state == "verified" || state == "observed" && r.Tool == "coding.run") {
		if err = a.advanceWorkflow(ctx, tx, r); err != nil {
			return err
		}
	}
	if r.Workflow != "" && (state == "failed" || state == "cancelled" || state == "expired") {
		if err = a.propagateWorkflowStop(ctx, tx, r, state); err != nil {
			return err
		}
	}
	if r.Tool == "coding.run" && state == "observed" {
		if err = a.recordCodingRunHandoff(ctx, tx, r, result.result); err != nil {
			return err
		}
	}
	if r.Tool == "coding.apply" && state == "verified" {
		if err = a.recordCodingApplyMemory(ctx, tx, r, result.result); err != nil {
			return err
		}
	}
	if state == "verified" && r.Task != "" && r.Workflow == "" && r.Tool != "settings.update" {
		next := ""
		switch r.Tool {
		case "task.update":
			next = r.Payload.Status
		case "email.draft", "file.create", "file.edit", "file.mkdir", "file.move", "github.issue":
			next = "in_progress"
		case "email.send", "github.comment":
			next = "waiting"
		case "calendar.delete", "coding.apply":
			next = "awaiting_review"
		case "github.issue.update":
			if r.Payload.Status == "closed" {
				next = "awaiting_review"
			} else {
				next = "in_progress"
			}
		case "calendar.create", "calendar.update":
			if len(r.Payload.Attendees) > 0 {
				next = "waiting"
			}
		}
		if _, err = tx.Exec(ctx, `WITH target AS (
 SELECT CASE WHEN $3<>'' THEN $3 WHEN t.kind='scheduling' THEN 'completed' ELSE 'in_progress' END AS status
 FROM tasks t WHERE t.owner=$1 AND t.id=$2
 ), t AS (
 UPDATE tasks SET status=(SELECT status FROM target),updated_at=now()
 WHERE owner=$1 AND id=$2 AND (status NOT IN('dismissed','completed') OR $5::boolean)
 AND status IS DISTINCT FROM (SELECT status FROM target) RETURNING id,status
 )
 INSERT INTO task_events(owner,task,status,reason) SELECT $1,id,status,$4 FROM t`, r.Owner, r.Task, next, "Verified run "+r.ID, r.Tool == "task.update"); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, r.Owner, r.Tool+" • "+state); err != nil {
		return err
	}
	return nil
}

func shouldSkipSyncedSource(provider string, cfg connectionConfig, p settings, s source) bool {
	return sourceExcluded(s.Title, s.Body, cfg.Exclude) ||
		(provider != "files" && !s.At.IsZero() && s.At.Before(time.Now().AddDate(0, 0, -p.RetentionDays)))
}

func (a *app) reconcileVerifiedReceiptMemory(ctx context.Context, tx pgx.Tx, r runRecord, synced source) error {
	var connProvider string
	var connCfgRaw, userSettingsRaw []byte
	err := tx.QueryRow(ctx, `SELECT c.provider,c.config,u.settings
 FROM connections c JOIN users u ON u.id=c.owner WHERE c.owner=$1 AND c.id=$2`, r.Owner, r.Connection).Scan(&connProvider, &connCfgRaw, &userSettingsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if connProvider == "" || connProvider == "demo" {
		return nil
	}
	var connCfg connectionConfig
	if len(connCfgRaw) > 0 {
		if err = json.Unmarshal(connCfgRaw, &connCfg); err != nil {
			return err
		}
	}
	userCfg := defaults()
	if len(userSettingsRaw) > 0 {
		if err = json.Unmarshal(userSettingsRaw, &userCfg); err != nil {
			return err
		}
	}
	// Never physically delete sources inside run finalization (cascade would erase run/workflow rows).
	if synced.Deleted || shouldSkipSyncedSource(connProvider, connCfg, userCfg, synced) {
		return nil
	}
	var srcID, oldHash string
	err = tx.QueryRow(ctx, `SELECT id::text,content_hash FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`,
		r.Owner, r.Connection, synced.ID).Scan(&srcID, &oldHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err = ingest(ctx, tx, r.Owner, r.Connection, connProvider, userCfg.Timezone, synced); err != nil {
		return err
	}
	if r.Workflow == "" || oldHash == "" {
		return nil
	}
	var newHash string
	err = tx.QueryRow(ctx, `SELECT content_hash FROM sources WHERE owner=$1 AND id=$2::uuid`, r.Owner, srcID).Scan(&newHash)
	if errors.Is(err, pgx.ErrNoRows) || newHash == "" || newHash == oldHash {
		return err
	}
	return event(ctx, tx, r.Owner, r.ID, "receipt_synced", map[string]string{
		"source": srcID, "old_hash": oldHash, "new_hash": newHash,
	})
}

func ingestSyncedSource(ctx context.Context, tx pgx.Tx, owner, connID, provider string, cfg connectionConfig, p settings, s source) error {
	if shouldSkipSyncedSource(provider, cfg, p, s) {
		s.Deleted = true
	}
	return ingest(ctx, tx, owner, connID, provider, p.Timezone, s)
}
