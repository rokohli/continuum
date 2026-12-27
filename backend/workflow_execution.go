package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const workflowReviewUnavailable = `(s.state='awaiting_approval' AND EXISTS(SELECT 1 FROM proactive_suggestions p WHERE (p.owner,p.workflow)=(w.owner,w.id))
 AND NOT EXISTS(SELECT 1 FROM proactive_current cur WHERE (cur.owner,cur.workflow)=(w.owner,w.id)
 AND (cur.source IS NULL OR w.source_hash=cur.source_hash)
 AND (w.task IS NULL OR EXISTS(SELECT 1 FROM tasks t WHERE (t.owner,t.id)=(w.owner,w.task)
   AND t.updated_at=w.task_version AND t.status IN('open','in_progress','waiting','awaiting_review')))
 AND NOT EXISTS(SELECT 1 FROM proactive_suggestions prior WHERE (prior.owner,prior.task)=(cur.owner,cur.task)
 AND (prior.dismissed_at IS NOT NULL OR prior.snoozed_until>now()))))`

const workflowCancelledProviderCheck = `(r.reviewed_account<>'' AND c.status='connected' AND coalesce(c.provider IN('gmail','calendar','github'),false)
 AND (c.provider<>'github' OR r.payload ?& ARRAY['repositoryId','repositoryOwnerId']))`

func (a *app) workflows(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `WITH listed AS (
 SELECT w.id,w.goal,w.version,w.created_at,w.completion,s.state,coalesce(w.task,(SELECT task FROM proactive_suggestions p WHERE (p.owner,p.workflow)=(w.owner,w.id))) AS task,w.automatic,
 CASE WHEN length(w.goal)<=92 OR w.automatic THEN concise_activity_title(w.goal)
 ELSE concat_ws(' · ',activity_action_title(first_step.tool,first_step.payload),
 CASE WHEN w.step_count>1 THEN (w.step_count-1)||' more '||CASE WHEN w.step_count=2 THEN 'step' ELSE 'steps' END END) END AS title,
 CASE WHEN s.state='completed' THEN (SELECT max(e.created_at) FROM runs r JOIN run_events e ON (e.owner,e.run)=(r.owner,r.id)
 WHERE (r.owner,r.workflow)=(w.owner,w.id) AND e.stage='verified') END AS completed_at,
 w.expires_at,
 `+workflowReviewUnavailable+` AS unavailable
 FROM workflows w JOIN workflow_status s USING(owner,id)
 LEFT JOIN runs first_step ON (first_step.owner,first_step.workflow)=(w.owner,w.id) AND first_step.workflow_step=1
 WHERE w.owner=$1
 ), grouped AS (
 SELECT listed.*,CASE
 WHEN state='awaiting_approval' AND NOT unavailable THEN 'approval'
 WHEN state IN('running','cancelling') THEN 'running'
 WHEN state='waiting' OR (state IN('failed','partially_completed') AND expires_at>now()) THEN 'attention'
 ELSE 'history' END AS activity_group
 FROM listed
 )
 SELECT coalesce(jsonb_agg(to_jsonb(p) ORDER BY p.created_at DESC),'[]') FROM (
 SELECT * FROM grouped ORDER BY (activity_group<>'history') DESC,created_at DESC,id LIMIT 50)p`, uid(r))
}

type workflowDetailStep struct {
	Tool    string `json:"tool"`
	State   string `json:"state"`
	Payload struct {
		Repository string `json:"repository"`
	} `json:"payload"`
	Outcome struct {
		Verification string `json:"verification"`
		URL          string `json:"url"`
		Summary      string `json:"summary"`
		Error        string `json:"error"`
	} `json:"outcome"`
}

type workflowDetailView struct {
	Raw   json.RawMessage        `json:"-"`
	State string                 `json:"state"`
	Steps []workflowDetailStep   `json:"steps"`
}

func (a *app) workflowDetail(w http.ResponseWriter, r *http.Request) {
	detail, svcErr := a.GetWorkflow(r.Context(), uid(r), sqlID(r))
	if svcErr != nil {
		writeServiceError(w, svcErr)
		return
	}
	encode(w, 200, detail.Raw)
}

func (a *app) GetWorkflow(ctx context.Context, owner, id string) (workflowDetailView, *serviceError) {
	if !uuidRE.MatchString(id) {
		return workflowDetailView{}, svcFail(404, "Workflow not found")
	}
	var raw json.RawMessage
	err := a.db.QueryRow(ctx, `SELECT to_jsonb(w)-'owner'-'approved_hash'-'source_hash'||jsonb_build_object('state',s.state,'unavailable',`+workflowReviewUnavailable+`,'steps',(
 SELECT coalesce(jsonb_agg((to_jsonb(r)-'owner'-'reviewed_account')||jsonb_build_object('provider',c.provider,'account',coalesce(nullif(r.reviewed_account,''),c.account),
 'can_check_after_cancel',`+workflowCancelledProviderCheck+`,'finished_at',(
 SELECT max(e.created_at) FROM run_events e WHERE (e.owner,e.run)=(r.owner,r.id) AND e.stage=r.state),'events',(
 SELECT coalesce(jsonb_agg(to_jsonb(e)-'owner'-'run' ORDER BY e.id),'[]') FROM run_events e WHERE (e.owner,e.run)=(r.owner,r.id)
 )) ORDER BY r.workflow_step),'[]')
 FROM runs r LEFT JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id) WHERE (r.owner,r.workflow)=(w.owner,w.id)))
 FROM workflows w JOIN workflow_status s USING(owner,id) WHERE w.owner=$1 AND w.id=$2`, owner, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(raw) == 0) {
		return workflowDetailView{}, svcFail(404, "Workflow not found")
	}
	if err != nil {
		return workflowDetailView{}, svcInternal(err)
	}
	detail := workflowDetailView{Raw: raw}
	if err := json.Unmarshal(raw, &detail); err != nil {
		return workflowDetailView{}, svcInternal(err)
	}
	return detail, nil
}

func (a *app) decideWorkflow(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Hash    string
		Version int
		Step    int
	}
	if !decode(w, r, &input) {
		return
	}
	decision := r.PathValue("decision")
	if input.Step < 0 || (input.Step > 0 && decision != "retry" && decision != "reconcile") {
		fail(w, 400, "Invalid workflow step")
		return
	}
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	if !uuidRE.MatchString(id) {
		fail(w, 404, "Workflow not found")
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var planHash, approvedHash, completion string
	var cancelled, expired bool
	var version, stepCount int
	err = tx.QueryRow(ctx, `SELECT plan_hash,approved_hash,cancelled_at IS NOT NULL,expires_at<=now(),version,completion,step_count
 FROM workflows WHERE owner=$1 AND id=$2 FOR UPDATE`, owner, id).Scan(&planHash, &approvedHash, &cancelled, &expired, &version, &completion, &stepCount)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Workflow not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if input.Step > stepCount {
		fail(w, 400, "Invalid workflow step")
		return
	}
	if (cancelled && decision != "reconcile") || input.Version != version || input.Hash != planHash {
		fail(w, 409, "Workflow changed or was cancelled")
		return
	}
	if decision == "cancel" || decision == "reject" {
		if decision == "reject" && approvedHash != "" {
			fail(w, 409, "This workflow already has approval")
			return
		}
		var pending bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND workflow=$2 AND state<>$3)`, owner, id, workflowReceiptState(completion)).Scan(&pending)
		if err != nil {
			internal(w, err)
			return
		}
		if !pending {
			fail(w, 409, "This workflow is complete")
			return
		}
		if _, err = tx.Exec(ctx, `UPDATE workflows SET cancelled_at=now() WHERE owner=$1 AND id=$2`, owner, id); err == nil {
			_, err = tx.Exec(ctx, `WITH skipped AS(UPDATE runs SET state='cancelled' WHERE owner=$1 AND workflow=$2 AND state IN('approval','queued') RETURNING id),
 stopped AS(UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE owner=$1 AND kind='run' AND target IN(SELECT id FROM skipped)),
 cancelling AS(UPDATE runs SET state='cancelled' WHERE owner=$1 AND workflow=$2 AND state='executing' AND tool='coding.run' RETURNING id)
 INSERT INTO run_events(owner,run,stage,data)
 SELECT $1,id,'cancelled','{}'::jsonb FROM skipped
 UNION ALL SELECT $1,id,'cancelling','{}'::jsonb FROM cancelling`, owner, id)
		}
	} else {
		if decision != "approve" && decision != "retry" && decision != "reconcile" {
			fail(w, 404, "Unknown workflow action")
			return
		}
		if decision == "approve" && (approvedHash != "" || expired) ||
			decision == "retry" && expired || decision != "approve" && approvedHash != planHash {
			fail(w, 409, "Approval is unavailable or already recorded")
			return
		}
		plan, err := loadWorkflowPlan(ctx, tx, owner, id)
		if err != nil || len(plan.Steps) == 0 || workflowHash(plan) != planHash {
			fail(w, 409, "Workflow steps changed. Prepare a new plan.")
			return
		}
		if decision != "reconcile" {
			current, err := workflowEvidenceCurrent(ctx, tx, owner, plan)
			if err != nil {
				internal(w, err)
				return
			}
			if !current {
				fail(w, 409, "Source evidence or task state changed. Prepare a new plan.")
				return
			}
		}
		if decision == "approve" {
			for _, step := range plan.Steps {
				if isComputerUseTool(step.Tool) {
					_ = tx.Rollback(ctx)
					a.auditSecurityFailure(ctx, owner, "Blocked computer-use workflow approval: "+redactComputerUseText(step.Tool))
					fail(w, 403, "Browser and desktop automation tools are disabled by the computer-use security gate")
					return
				}
			}
			if completion == "coding_reports" {
				overlaps, err := codingApprovalOverlaps(ctx, tx, owner, id, true)
				if err != nil {
					internal(w, err)
					return
				}
				if overlaps {
					fail(w, 409, "A coding step matches a run that is already active or approved in another workflow")
					return
				}
			}
			var destinationsCurrent bool
			err = tx.QueryRow(ctx, `SELECT NOT EXISTS(
 SELECT 1 FROM runs r JOIN workflows w ON (w.owner,w.id)=(r.owner,r.workflow)
 LEFT JOIN connections c ON (c.owner,c.id)=(r.owner,r.connection)
 WHERE w.owner=$1 AND w.id=$2 AND (
 (r.reviewed_account<>'' AND c.account IS DISTINCT FROM r.reviewed_account)
 OR w.automatic AND r.tool IN('email.draft','calendar.create')
 AND (c.status IS DISTINCT FROM 'connected' OR CASE r.tool
 WHEN 'email.draft' THEN NOT ($3=ANY(regexp_split_to_array(c.scopes,'[ ,]+')))
 WHEN 'calendar.create' THEN NOT ($4=ANY(regexp_split_to_array(c.scopes,'[ ,]+')))
 OR NOT (coalesce(c.config->'selected','[]') ? (r.payload->>'calendar')
 OR r.payload->>'calendar'='primary' AND coalesce(c.config->'selected','[]') IN ('[]','null')) END)))`,
				owner, id, gmailCompose, calendarWrite).Scan(&destinationsCurrent)
			if err != nil {
				internal(w, err)
				return
			}
			if !destinationsCurrent {
				fail(w, 409, "A connected account or destination changed. Prepare a new plan.")
				return
			}
			if err = validateApprovedFiles(ctx, tx, owner, id); err != nil {
				fail(w, 409, "A file or its permissions changed. Prepare a new plan.")
				return
			}
			if _, err = tx.Exec(ctx, `UPDATE workflows SET approved_hash=plan_hash,approved_at=now(),expires_at=least(expires_at,now()+interval '30 minutes') WHERE owner=$1 AND id=$2`, owner, id); err == nil {
				err = queueWorkflowEntrySteps(ctx, tx, owner, plan, map[string]string{"workflow": id, "actor": "user"})
			}
			if err != nil {
				internal(w, err)
				return
			}
		} else {
			if completion == "coding_reports" && decision == "retry" {
				fail(w, 409, "Review the runner receipt before preparing a fresh coding workflow")
				return
			}
			wantState := "failed"
			if decision == "reconcile" {
				wantState = "uncertain"
			}
			var target, stage, tool string
			err = tx.QueryRow(ctx, `SELECT r.id,r.state,r.tool FROM runs r LEFT JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id)
 WHERE r.owner=$1 AND r.workflow=$2 AND r.state=$3
 AND r.workflow_retries<2
 AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.owner=r.owner AND j.kind='run' AND j.target=r.id AND j.active)
 AND ($5=0 OR r.workflow_step=$5)
 AND ($3<>'failed' OR (r.tool NOT LIKE 'file.%' AND coalesce(r.outcome->>'retryable','true')='true'))
 AND (NOT $4 OR r.state='uncertain' AND `+workflowCancelledProviderCheck+`)
 ORDER BY r.workflow_step LIMIT 1`, owner, id, wantState, cancelled, input.Step).Scan(&target, &stage, &tool)
			if err != nil || decision == "retry" && (stage != "failed" || !workflowRetryable(ctx, tx, owner, target)) || decision == "reconcile" && stage != "uncertain" {
				fail(w, 409, "This step has no safe retry for that operation")
				return
			}
			next := "queued"
			if decision == "reconcile" {
				switch toolRegistry[tool].Provider {
				case "gmail", "calendar", "github":
					allowed, err := a.providerRecoveryAllowed(ctx, tx, owner, target, tool)
					if err != nil {
						internal(w, err)
						return
					}
					if !allowed {
						fail(w, 409, "The originally reviewed account or destination is unavailable")
						return
					}
				}
				next = "executing"
			}
			reserved, err := reserveRunRecovery(ctx, tx, owner, target)
			if err != nil {
				internal(w, err)
				return
			}
			if !reserved {
				fail(w, 409, "This step reached its retry limit or is still running")
				return
			}
			if err = queueWorkflowStep(ctx, tx, owner, id, target, next); err != nil {
				internal(w, err)
				return
			}
		}
	}
	if err == nil && (decision == "approve" || decision == "reject") {
		_, err = tx.Exec(ctx, `UPDATE proactive_suggestions SET
 accepted_at=CASE WHEN $3='approve' THEN coalesce(accepted_at,now()) ELSE accepted_at END,
 dismissed_at=CASE WHEN $3='reject' THEN coalesce(dismissed_at,now()) ELSE dismissed_at END
 WHERE owner=$1 AND workflow=$2`, owner, id, decision)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, true)
}

func workflowRetryable(ctx context.Context, tx pgx.Tx, owner, id string) bool {
	var retryable bool
	err := tx.QueryRow(ctx, `SELECT tool NOT LIKE 'file.%' AND coalesce(outcome->>'retryable','true')='true' FROM runs WHERE owner=$1 AND id=$2`, owner, id).Scan(&retryable)
	return err == nil && retryable
}

func queueWorkflowStep(ctx context.Context, tx pgx.Tx, owner, workflow, id, stage string) error {
	return queueWorkflowStepData(ctx, tx, owner, workflow, id, stage, map[string]string{"workflow": workflow})
}

func queueWorkflowStepData(ctx context.Context, tx pgx.Tx, owner, workflow, id, stage string, data any) error {
	_, err := tx.Exec(ctx, `UPDATE runs SET state=$3,approved_at=coalesce(approved_at,now()),
 execute_until=(SELECT expires_at FROM workflows WHERE owner=$1 AND id=$4)
 WHERE owner=$1 AND id=$2`, owner, id, stage, workflow)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, id)
	}
	if err != nil {
		return err
	}
	return event(ctx, tx, owner, id, stage, data)
}

func queueWorkflowEntrySteps(ctx context.Context, tx pgx.Tx, owner string, plan workflowPlan, data any) error {
	if !plan.DAG {
		return queueWorkflowStepData(ctx, tx, owner, plan.ID, plan.Steps[0].ID, "queued", data)
	}
	for _, step := range plan.Steps {
		if len(step.DependsOn) == 0 {
			if err := queueWorkflowStepData(ctx, tx, owner, plan.ID, step.ID, "queued", data); err != nil {
				return err
			}
		}
	}
	return nil
}

func workflowRunPermission(ctx context.Context, tx pgx.Tx, r runRecord, recovering bool) (bool, error) {
	plan, err := loadWorkflowPlan(ctx, tx, r.Owner, r.Workflow)
	if err != nil {
		return false, err
	}
	var approved string
	var cancelled bool
	err = tx.QueryRow(ctx, `SELECT approved_hash,cancelled_at IS NOT NULL FROM workflows WHERE owner=$1 AND id=$2`, r.Owner, r.Workflow).Scan(&approved, &cancelled)
	if err != nil || approved == "" || workflowHash(plan) != approved || cancelled && !recovering {
		return false, err
	}
	var ready bool
	if plan.DAG {
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS(
 SELECT 1 FROM runs cur
 CROSS JOIN LATERAL unnest(coalesce(cur.depends_on, '{}'::int[])) AS dep(step)
 LEFT JOIN runs p ON (p.owner,p.workflow,p.workflow_step)=(cur.owner,cur.workflow,dep.step)
 WHERE cur.owner=$1 AND cur.id=$2 AND (p.id IS NULL OR p.state<>$3))`, r.Owner, r.ID, workflowReceiptState(plan.Completion)).Scan(&ready)
	} else {
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM runs p JOIN runs cur ON (p.owner,p.workflow)=(cur.owner,cur.workflow)
 WHERE cur.owner=$1 AND cur.id=$2 AND p.workflow_step<cur.workflow_step AND p.state<>$3)`, r.Owner, r.ID, workflowReceiptState(plan.Completion)).Scan(&ready)
	}
	if err != nil || !ready || recovering {
		return ready, err
	}
	return workflowEvidenceCurrent(ctx, tx, r.Owner, plan)
}

func workflowReceiptState(completion string) string {
	if completion == "coding_reports" {
		return "observed"
	}
	return "verified"
}

func (a *app) advanceWorkflow(ctx context.Context, tx pgx.Tx, r runRecord) error {
	var cancelled, expired, dag bool
	var completion string
	err := tx.QueryRow(ctx, `SELECT cancelled_at IS NOT NULL,expires_at<=clock_timestamp(),dag,completion
 FROM workflows WHERE owner=$1 AND id=$2`, r.Owner, r.Workflow).Scan(&cancelled, &expired, &dag, &completion)
	if err != nil || cancelled {
		return err
	}
	if dag {
		rows, err := tx.Query(ctx, `SELECT cur.id::text FROM runs cur
 WHERE cur.owner=$1 AND cur.workflow=$2 AND cur.state='approval'
 AND NOT EXISTS(
   SELECT 1 FROM unnest(coalesce(cur.depends_on, '{}'::int[])) AS dep(step)
   LEFT JOIN runs pre ON (pre.owner,pre.workflow,pre.workflow_step)=(cur.owner,cur.workflow,dep.step)
   WHERE pre.id IS NULL OR pre.state<>$3
 )
 ORDER BY cur.workflow_step`, r.Owner, r.Workflow, workflowReceiptState(completion))
		if err != nil {
			return err
		}
		var ready []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ready = append(ready, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if len(ready) > 0 {
			if expired {
				return expireWorkflowSteps(ctx, tx, r, "")
			}
			for _, next := range ready {
				if err := queueWorkflowStep(ctx, tx, r.Owner, r.Workflow, next, "queued"); err != nil {
					return err
				}
			}
			return nil
		}
		if expired {
			return expireWorkflowSteps(ctx, tx, r, "")
		}
		return nil
	}
	var next string
	err = tx.QueryRow(ctx, `SELECT coalesce((SELECT id::text FROM runs
 WHERE owner=$1 AND workflow=$2 AND state='approval' ORDER BY workflow_step LIMIT 1),'')`, r.Owner, r.Workflow).Scan(&next)
	if err != nil {
		return err
	}
	if next != "" {
		if expired {
			return expireWorkflowSteps(ctx, tx, r, "")
		}
		return queueWorkflowStep(ctx, tx, r.Owner, r.Workflow, next, "queued")
	}
	if r.Tool == "coding.run" {
		return nil
	}
	_, err = tx.Exec(ctx, `WITH t AS(UPDATE tasks t SET
 status=CASE WHEN w.completion='scheduled' THEN 'completed' ELSE 'awaiting_review' END,updated_at=now()
 FROM workflows w WHERE (t.owner,t.id)=(w.owner,w.task) AND w.owner=$1 AND w.id=$2
 AND t.status IN('open','in_progress','waiting','awaiting_review') AND NOT EXISTS(
 SELECT 1 FROM runs r WHERE (r.owner,r.workflow)=(w.owner,w.id) AND r.state<>'verified')
 RETURNING t.id,t.status)
 INSERT INTO task_events(owner,task,status,reason) SELECT $1,id,status,'Verified workflow '||$2::text FROM t`, r.Owner, r.Workflow)
	return err
}

func (a *app) propagateWorkflowStop(ctx context.Context, tx pgx.Tx, r runRecord, terminalState string) error {
	if r.Workflow == "" {
		return nil
	}
	var dag bool
	var step int
	err := tx.QueryRow(ctx, `SELECT w.dag,coalesce(r.workflow_step,0)
 FROM workflows w JOIN runs r ON (r.owner,r.workflow)=(w.owner,w.id)
 WHERE w.owner=$1 AND w.id=$2 AND r.id=$3`, r.Owner, r.Workflow, r.ID).Scan(&dag, &step)
	if errors.Is(err, pgx.ErrNoRows) || !dag || step == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH RECURSIVE blocked(step) AS (
 SELECT child.workflow_step FROM runs child
 WHERE child.owner=$1 AND child.workflow=$2 AND child.depends_on @> ARRAY[$3::int]
 UNION
 SELECT child.workflow_step FROM runs child
 JOIN blocked b ON child.owner=$1 AND child.workflow=$2 AND child.depends_on @> ARRAY[b.step]
),
cancelled_children AS (
 UPDATE runs SET state='cancelled',
  outcome=jsonb_build_object(
   'error', 'Blocked because prerequisite step ' || $3::int || ' ended as ' || $4::text,
   'blockedByStep', $3::int,
   'blockedByRun', $5::text
  )
 WHERE owner=$1 AND workflow=$2 AND workflow_step IN (SELECT step FROM blocked)
  AND state IN ('approval', 'queued')
 RETURNING id
),
stopped_jobs AS (
 UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND kind='run' AND target IN (SELECT id FROM cancelled_children)
)
INSERT INTO run_events(owner,run,stage,data)
SELECT $1,id,'cancelled',jsonb_build_object('reason','Blocked because prerequisite step '||$3::int||' ended as '||$4::text,'blockedByRun',$5::text)
FROM cancelled_children`, r.Owner, r.Workflow, step, terminalState, r.ID)
	return err
}

func expireWorkflowSteps(ctx context.Context, tx pgx.Tx, r runRecord, queued string) error {
	_, err := tx.Exec(ctx, `WITH expired AS(UPDATE runs SET state='expired'
 WHERE owner=$1 AND workflow=$2 AND (state='approval' OR (state='queued' AND (id=nullif($3,'')::uuid OR EXISTS(SELECT 1 FROM workflows w WHERE w.owner=$1 AND w.id=$2 AND w.dag))))
 RETURNING id),
 stopped AS(UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND kind='run' AND target IN(SELECT id FROM expired))
 INSERT INTO run_events(owner,run,stage,data) SELECT $1,id,'expired','{}' FROM expired`, r.Owner, r.Workflow, queued)
	return err
}

func fileError(state, message string) (effect, string) {
	return effect{result: map[string]any{"error": message, "retryable": false}}, state
}

func (a *app) executeFileRun(ctx context.Context, j job, r runRecord) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if r.Payload.File == nil || !workflowAllowed(r.Tool) {
		result, state := fileError("failed", "Invalid approved file action")
		return a.finishRun(ctx, j, r, state, result)
	}
	for {
		tx, err := a.db.Begin(ctx)
		if err != nil {
			return err
		}
		done, err := a.fileRunTransaction(ctx, tx, j, &r)
		_ = tx.Rollback(ctx)
		if done || err != nil {
			return err
		}
	}
}

func (a *app) fileRunTransaction(ctx context.Context, tx pgx.Tx, j job, r *runRecord) (bool, error) {
	if err := lockOwner(ctx, tx, r.Owner); err != nil {
		return true, err
	}
	var live, cancelled, expired, connected bool
	var cfg connectionConfig
	err := tx.QueryRow(ctx, `SELECT w.cancelled_at IS NOT NULL,w.expires_at<=clock_timestamp(),
 EXISTS(SELECT 1 FROM jobs WHERE id=$3 AND lease_token=$4 AND active AND lease_until>now()),
 c.status='connected',c.config
 FROM runs r JOIN workflows w ON (r.owner,r.workflow)=(w.owner,w.id)
 JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id) AND c.provider='files'
 WHERE r.owner=$1 AND r.id=$2 AND r.state='executing'`, r.Owner, r.ID, j.id, j.lease).Scan(&cancelled, &expired, &live, &connected, &cfg)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !live {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	finish := func(ex *fileExecution, result effect, state string) (bool, error) {
		if state == "expired" {
			if err := expireWorkflowSteps(ctx, tx, *r, ""); err != nil {
				return true, err
			}
		}
		if err := a.finalizeRun(ctx, tx, j, *r, state, result); err != nil {
			return true, err
		}
		if state == "verified" {
			if _, err := tx.Exec(ctx, `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND target=$2 AND kind='sync' AND active`, r.Owner, r.Connection); err != nil {
				return true, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'sync',$2) ON CONFLICT DO NOTHING`, r.Owner, r.Connection); err != nil {
				return true, err
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return true, err
		}
		if ex != nil {
			ex.cleanup(*r, state)
		}
		return true, nil
	}
	p := r.Payload.File
	c := connection{Owner: r.Owner, Config: cfg}
	if connected {
		c.Status = "connected"
	}
	if !fileWritable(c, p.Path, fileDestructive(r.Tool)) || p.Grant != cfg.WriteGrant ||
		p.Destination != "" && !fileWritable(c, p.Destination, false) {
		result, state := fileError(stageFor(r.Ref != ""), "File permissions changed. Review the actual path before preparing another action.")
		return finish(nil, result, state)
	}
	allowed, err := workflowRunPermission(ctx, tx, *r, r.Ref != "")
	if err != nil || !allowed {
		result, state := fileError(stageFor(r.Ref != ""), "Workflow approval or evidence changed")
		return finish(nil, result, state)
	}
	if r.Ref == "" && expired && !cancelled {
		result, state := fileError("expired", "Approval expired before the file operation")
		return finish(nil, result, state)
	}
	ex, err := openFileExecution(*r)
	if err != nil {
		result, state := fileError(stageFor(r.Ref != ""), "The approved directory changed or is unavailable")
		return finish(nil, result, state)
	}
	defer ex.close()
	policyChanged := false
	if r.Automatic && !cancelled {
		policy, err := currentApprovalPolicy(ctx, tx, r.Owner)
		if err != nil {
			return true, err
		}
		policyChanged = !policyAllowsStep(policy, r.Tool)
	}
	if r.Ref == "" && policyChanged {
		result, state := fileError("failed", errAutomaticApprovalChanged.Error())
		return finish(ex, result, state)
	}
	if r.Ref == "" && !cancelled {
		ref, err := ex.stageFile(*r)
		if err != nil {
			result, state := fileError("failed", "Could not stage the file. Verify the reviewed version and directory permissions.")
			return finish(ex, result, state)
		}
		if _, err = tx.Exec(ctx, `UPDATE runs SET provider_ref=$3 WHERE owner=$1 AND id=$2`, r.Owner, r.ID, ref); err != nil {
			return true, err
		}
		r.Ref = ref
		return false, tx.Commit(ctx)
	}
	result, state := ex.apply(*r, !cancelled && !expired && !policyChanged)
	if state == "cancelled" && !cancelled {
		if expired {
			result, state = fileError("expired", "Approval expired before the file operation")
		} else if policyChanged {
			result, state = fileError("failed", errAutomaticApprovalChanged.Error())
		}
	}
	return finish(ex, result, state)
}

func (a *app) workflowSubmitted(ctx context.Context, j job, r runRecord, ref string, accepted bool) error {
	stage := "submission_attempted"
	if accepted {
		stage = "provider_confirmed"
	}
	_, err := a.db.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data)
 SELECT $1,$2,$3,jsonb_build_object('receipt',$4::text)
 WHERE EXISTS(SELECT 1 FROM jobs WHERE id=$5 AND lease_token=$6 AND active)`, r.Owner, r.ID, stage, ref, j.id, j.lease)
	return err
}

func updateWorkflowSyncReceipts(ctx context.Context, tx pgx.Tx, c connection, cursor []byte) error {
	switch c.Provider {
	case "files":
		_, err := tx.Exec(ctx, `UPDATE runs r SET outcome=outcome||jsonb_build_object('synchronized',true,'synchronizedAt',now())
 WHERE r.owner=$1 AND r.connection=$2 AND r.workflow IS NOT NULL AND r.state='verified' AND r.tool LIKE 'file.%'
 AND coalesce(r.outcome->>'synchronized','false')='false' AND (
 (r.tool='file.mkdir' AND r.outcome->>'indexState'='no searchable content')
 OR ($3::jsonb->>coalesce(r.payload#>>'{file,destination}',r.payload#>>'{file,path}')) LIKE ('v2-'||(r.outcome->>'contentHash')||':%')
 AND (r.tool NOT IN('file.move','file.rename') OR NOT ($3::jsonb ? (r.payload#>>'{file,path}'))))`, c.Owner, c.ID, cursor)
		return err
	case "calendar", "github":
		_, err := tx.Exec(ctx, `UPDATE runs r SET outcome=outcome||jsonb_build_object('synchronized',true,'synchronizedAt',now())
 WHERE r.owner=$1 AND r.connection=$2 AND r.workflow IS NOT NULL AND r.state='verified'
 AND coalesce(r.outcome->>'synchronized','false')='false'
 AND EXISTS(SELECT 1 FROM sources s WHERE (s.owner,s.connection)=(r.owner,r.connection) AND NOT s.suppressed AND
 s.remote_id=CASE r.tool WHEN 'calendar.create' THEN (r.payload->>'calendar')||':'||r.provider_ref
 WHEN 'github.issue' THEN (r.payload->>'repository')||'#'||r.provider_ref END)`, c.Owner, c.ID)
		return err
	}
	return nil
}

func (a *app) workflowFocus(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `WITH active AS (
 SELECT t.id,t.title,t.project,t.status,t.priority,t.due_at,t.updated_at,
 EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks p ON (p.owner,p.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND p.status<>'completed') AS has_dependencies,
 EXISTS(SELECT 1 FROM tasks activity WHERE activity.owner=t.owner AND t.project<>'' AND activity.project=t.project
 AND activity.status IN('open','in_progress','waiting','awaiting_review') AND activity.updated_at>now()-interval '14 days') AS active_project
 FROM tasks t WHERE t.owner=$1 AND t.origin<>'demo' AND t.status IN('open','in_progress','waiting','awaiting_review','blocked')
 ), scored AS (
 SELECT *, (4-priority)*10 AS priority_points,
 CASE WHEN due_at<=now() THEN 25 WHEN due_at<=now()+interval '7 days' THEN 15 ELSE 0 END AS due_points,
 CASE WHEN active_project THEN 5 ELSE 0 END AS project_points,
 CASE WHEN updated_at>now()-interval '7 days' THEN 5 ELSE 0 END AS recency_points,
 CASE WHEN has_dependencies OR status='blocked' THEN -100 WHEN status IN('waiting','awaiting_review') THEN -10 ELSE 0 END AS blocker_points FROM active
 ) SELECT coalesce(jsonb_agg(to_jsonb(q) ORDER BY q.score DESC,q.due_at NULLS LAST,q.updated_at DESC,q.id),'[]') FROM (
 SELECT *,priority_points+due_points+project_points+recency_points+blocker_points AS score FROM scored
 ORDER BY score DESC,due_at NULLS LAST,updated_at DESC,id LIMIT 8)q`, uid(r))
}
