package execengine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"continuum/internal/core"
	"continuum/internal/tools"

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

// ValidateCodingWorkflowDAG normalizes depends_on indices and checks for cycles.
func ValidateCodingWorkflowDAG(steps []tools.WorkflowStepInput) (bool, int, error) {
	if len(steps) == 0 || !slices.ContainsFunc(steps, func(s tools.WorkflowStepInput) bool { return s.DependsOn != nil }) {
		return false, 0, nil
	}
	n := len(steps)
	edges := make([][]int, n+1)
	for i := range steps {
		stepNum := i + 1
		normalized := make([]int, 0, len(steps[i].DependsOn))
		for _, dep := range steps[i].DependsOn {
			if dep < 1 || dep > n {
				return false, 400, errors.New("Choose valid prerequisite step numbers")
			}
			if dep == stepNum {
				return false, 409, errors.New("Coding workflow dependencies cannot contain a cycle")
			}
			normalized = append(normalized, dep)
		}
		slices.Sort(normalized)
		normalized = slices.Compact(normalized)
		steps[i].DependsOn = normalized
		edges[stepNum] = normalized
	}
	if HasWorkflowCycle(n, edges) {
		return false, 409, errors.New("Coding workflow dependencies cannot contain a cycle")
	}
	return true, 0, nil
}

// HasWorkflowCycle returns true if the 1-indexed directed dependency graph has any cycle.
func HasWorkflowCycle(n int, deps [][]int) bool {
	indeg := make([]int, n+1)
	children := make([][]int, n+1)
	for step := 1; step <= n; step++ {
		indeg[step] = len(deps[step])
		for _, dep := range deps[step] {
			children[dep] = append(children[dep], step)
		}
	}
	queue := make([]int, 0, n)
	for step := 1; step <= n; step++ {
		if indeg[step] == 0 {
			queue = append(queue, step)
		}
	}
	visited := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		visited++
		for _, child := range children[cur] {
			indeg[child]--
			if indeg[child] == 0 {
				queue = append(queue, child)
			}
		}
	}
	return visited != n
}

// WorkflowsHTTP serves GET /api/workflows.
func (s *Service) WorkflowsHTTP(w http.ResponseWriter, r *http.Request, owner string) {
	core.QueryJSON(r.Context(), s.deps.DB, w, `WITH listed AS (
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
 SELECT * FROM grouped ORDER BY (activity_group<>'history') DESC,created_at DESC,id LIMIT 50)p`, owner)
}

// WorkflowDetailHTTP serves GET /api/workflows/{id}.
func (s *Service) WorkflowDetailHTTP(w http.ResponseWriter, r *http.Request, owner, id string) {
	detail, svcErr := s.GetWorkflow(r.Context(), owner, id)
	if svcErr != nil {
		core.WriteServiceError(w, svcErr)
		return
	}
	core.Encode(w, 200, detail.Raw)
}

// GetWorkflow loads a workflow detail view and validates its UUID format.
func (s *Service) GetWorkflow(ctx context.Context, owner, id string) (tools.WorkflowDetailView, *core.ServiceError) {
	if !core.UUIDRE.MatchString(id) {
		return tools.WorkflowDetailView{}, core.SvcFail(404, "Workflow not found")
	}
	var raw json.RawMessage
	err := s.deps.DB.QueryRow(ctx, `SELECT to_jsonb(w)-'owner'-'approved_hash'-'source_hash'||jsonb_build_object('state',s.state,'unavailable',`+workflowReviewUnavailable+`,'steps',(
 SELECT coalesce(jsonb_agg((to_jsonb(r)-'owner'-'reviewed_account')||jsonb_build_object('provider',c.provider,'account',coalesce(nullif(r.reviewed_account,''),c.account),
 'can_check_after_cancel',`+workflowCancelledProviderCheck+`,'finished_at',(
 SELECT max(e.created_at) FROM run_events e WHERE (e.owner,e.run)=(r.owner,r.id) AND e.stage=r.state),'events',(
 SELECT coalesce(jsonb_agg(to_jsonb(e)-'owner'-'run' ORDER BY e.id),'[]') FROM run_events e WHERE (e.owner,e.run)=(r.owner,r.id)
 )) ORDER BY r.workflow_step),'[]')
 FROM runs r LEFT JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id) WHERE (r.owner,r.workflow)=(w.owner,w.id)))
 FROM workflows w JOIN workflow_status s USING(owner,id) WHERE w.owner=$1 AND w.id=$2`, owner, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(raw) == 0) {
		return tools.WorkflowDetailView{}, core.SvcFail(404, "Workflow not found")
	}
	if err != nil {
		return tools.WorkflowDetailView{}, core.SvcInternal(err)
	}
	detail := tools.WorkflowDetailView{Raw: raw}
	if err := json.Unmarshal(raw, &detail); err != nil {
		return tools.WorkflowDetailView{}, core.SvcInternal(err)
	}
	return detail, nil
}

// DecideWorkflowHTTP handles POST /api/workflows/{id}/{decision} under the owner lock.
func (s *Service) DecideWorkflowHTTP(w http.ResponseWriter, r *http.Request, owner, id, decision string) {
	var input struct {
		Hash    string
		Version int
		Step    int
	}
	if !core.Decode(w, r, &input) {
		return
	}
	if input.Step < 0 || (input.Step > 0 && decision != "retry" && decision != "reconcile") {
		core.Fail(w, 400, "Invalid workflow step")
		return
	}
	ctx := r.Context()
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Workflow not found")
		return
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
		core.Internal(w, err)
		return
	}
	var planHash, approvedHash, completion string
	var cancelled, expired bool
	var version, stepCount int
	err = tx.QueryRow(ctx, `SELECT plan_hash,approved_hash,cancelled_at IS NOT NULL,expires_at<=now(),version,completion,step_count
 FROM workflows WHERE owner=$1 AND id=$2 FOR UPDATE`, owner, id).Scan(&planHash, &approvedHash, &cancelled, &expired, &version, &completion, &stepCount)
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 404, "Workflow not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	if input.Step > stepCount {
		core.Fail(w, 400, "Invalid workflow step")
		return
	}
	if (cancelled && decision != "reconcile") || input.Version != version || input.Hash != planHash {
		core.Fail(w, 409, "Workflow changed or was cancelled")
		return
	}
	if decision == "cancel" || decision == "reject" {
		if decision == "reject" && approvedHash != "" {
			core.Fail(w, 409, "This workflow already has approval")
			return
		}
		var pending bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND workflow=$2 AND state<>$3)`, owner, id, WorkflowReceiptState(completion)).Scan(&pending)
		if err != nil {
			core.Internal(w, err)
			return
		}
		if !pending {
			core.Fail(w, 409, "This workflow is complete")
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
			core.Fail(w, 404, "Unknown workflow action")
			return
		}
		if decision == "approve" && (approvedHash != "" || expired) ||
			decision == "retry" && expired || decision != "approve" && approvedHash != planHash {
			core.Fail(w, 409, "Approval is unavailable or already recorded")
			return
		}
		plan, err := s.deps.LoadWorkflowPlan(ctx, tx, owner, id)
		if err != nil || len(plan.Steps) == 0 || s.deps.WorkflowHash(plan) != planHash {
			core.Fail(w, 409, "Workflow steps changed. Prepare a new plan.")
			return
		}
		if decision != "reconcile" {
			current, err := s.deps.WorkflowEvidenceCurrent(ctx, tx, owner, plan)
			if err != nil {
				core.Internal(w, err)
				return
			}
			if !current {
				core.Fail(w, 409, "Source evidence or task state changed. Prepare a new plan.")
				return
			}
		}
		if decision == "approve" {
			for _, step := range plan.Steps {
				if core.IsComputerUseTool(step.Tool) {
					_ = tx.Rollback(ctx)
					core.AuditSecurityFailure(ctx, s.deps.DB, owner, "Blocked computer-use workflow approval: "+RedactComputerUseText(step.Tool))
					core.Fail(w, 403, "Browser and desktop automation tools are disabled by the computer-use security gate")
					return
				}
			}
			if completion == "coding_reports" {
				overlaps, err := CodingApprovalOverlaps(ctx, tx, owner, id, true)
				if err != nil {
					core.Internal(w, err)
					return
				}
				if overlaps {
					core.Fail(w, 409, "A coding step matches a run that is already active or approved in another workflow")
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
				owner, id, tools.GmailComposeScope, tools.CalendarWriteScope).Scan(&destinationsCurrent)
			if err != nil {
				core.Internal(w, err)
				return
			}
			if !destinationsCurrent {
				core.Fail(w, 409, "A connected account or destination changed. Prepare a new plan.")
				return
			}
			if err = ValidateApprovedFiles(ctx, tx, owner, id); err != nil {
				core.Fail(w, 409, "A file or its permissions changed. Prepare a new plan.")
				return
			}
			if _, err = tx.Exec(ctx, `UPDATE workflows SET approved_hash=plan_hash,approved_at=now(),expires_at=least(expires_at,now()+interval '30 minutes') WHERE owner=$1 AND id=$2`, owner, id); err == nil {
				err = QueueWorkflowEntrySteps(ctx, tx, owner, plan, map[string]string{"workflow": id, "actor": "user"})
			}
			if err != nil {
				core.Internal(w, err)
				return
			}
		} else {
			if completion == "coding_reports" && decision == "retry" {
				core.Fail(w, 409, "Review the runner receipt before preparing a fresh coding workflow")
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
			if err != nil || decision == "retry" && (stage != "failed" || !WorkflowRetryable(ctx, tx, owner, target)) || decision == "reconcile" && stage != "uncertain" {
				core.Fail(w, 409, "This step has no safe retry for that operation")
				return
			}
			next := "queued"
			if decision == "reconcile" {
				switch tools.Registry[tool].Provider {
				case "gmail", "calendar", "github":
					allowed, err := s.deps.ProviderRecoveryAllowed(ctx, tx, owner, target, tool)
					if err != nil {
						core.Internal(w, err)
						return
					}
					if !allowed {
						core.Fail(w, 409, "The originally reviewed account or destination is unavailable")
						return
					}
				}
				next = "executing"
			}
			reserved, err := s.deps.ReserveRunRecovery(ctx, tx, owner, target)
			if err != nil {
				core.Internal(w, err)
				return
			}
			if !reserved {
				core.Fail(w, 409, "This step reached its retry limit or is still running")
				return
			}
			if err = QueueWorkflowStep(ctx, tx, owner, id, target, next); err != nil {
				core.Internal(w, err)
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
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, true)
}

// WorkflowRetryable reports whether a workflow run is eligible for safe retry.
func WorkflowRetryable(ctx context.Context, tx pgx.Tx, owner, id string) bool {
	var retryable bool
	err := tx.QueryRow(ctx, `SELECT tool NOT LIKE 'file.%' AND coalesce(outcome->>'retryable','true')='true' FROM runs WHERE owner=$1 AND id=$2`, owner, id).Scan(&retryable)
	return err == nil && retryable
}

// QueueWorkflowStep queues a workflow step run with default metadata.
func QueueWorkflowStep(ctx context.Context, tx pgx.Tx, owner, workflow, id, stage string) error {
	return QueueWorkflowStepData(ctx, tx, owner, workflow, id, stage, map[string]string{"workflow": workflow})
}

// QueueWorkflowStepData transitions a workflow step run to stage, schedules its job, and records an event.
func QueueWorkflowStepData(ctx context.Context, tx pgx.Tx, owner, workflow, id, stage string, data any) error {
	_, err := tx.Exec(ctx, `UPDATE runs SET state=$3,approved_at=coalesce(approved_at,now()),
 execute_until=(SELECT expires_at FROM workflows WHERE owner=$1 AND id=$4)
 WHERE owner=$1 AND id=$2`, owner, id, stage, workflow)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, id)
	}
	if err != nil {
		return err
	}
	return core.RecordRunEvent(ctx, tx, owner, id, stage, data)
}

// QueueWorkflowEntrySteps queues step 1 (linear) or all root steps with empty dependencies (DAG).
func QueueWorkflowEntrySteps(ctx context.Context, tx pgx.Tx, owner string, plan tools.WorkflowPlan, data any) error {
	if !plan.DAG {
		return QueueWorkflowStepData(ctx, tx, owner, plan.ID, plan.Steps[0].ID, "queued", data)
	}
	for _, step := range plan.Steps {
		if len(step.DependsOn) == 0 {
			if err := QueueWorkflowStepData(ctx, tx, owner, plan.ID, step.ID, "queued", data); err != nil {
				return err
			}
		}
	}
	return nil
}

// WorkflowRunPermission verifies workflow hash approval, dependency readiness, and current source evidence.
func (s *Service) WorkflowRunPermission(ctx context.Context, tx pgx.Tx, r tools.RunRecord, recovering bool) (bool, error) {
	plan, err := s.deps.LoadWorkflowPlan(ctx, tx, r.Owner, r.Workflow)
	if err != nil {
		return false, err
	}
	var approved string
	var cancelled bool
	err = tx.QueryRow(ctx, `SELECT approved_hash,cancelled_at IS NOT NULL FROM workflows WHERE owner=$1 AND id=$2`, r.Owner, r.Workflow).Scan(&approved, &cancelled)
	if err != nil || approved == "" || s.deps.WorkflowHash(plan) != approved || cancelled && !recovering {
		return false, err
	}
	var ready bool
	if plan.DAG {
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS(
 SELECT 1 FROM runs cur
 CROSS JOIN LATERAL unnest(coalesce(cur.depends_on, '{}'::int[])) AS dep(step)
 LEFT JOIN runs p ON (p.owner,p.workflow,p.workflow_step)=(cur.owner,cur.workflow,dep.step)
 WHERE cur.owner=$1 AND cur.id=$2 AND (p.id IS NULL OR p.state<>$3))`, r.Owner, r.ID, WorkflowReceiptState(plan.Completion)).Scan(&ready)
	} else {
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM runs p JOIN runs cur ON (p.owner,p.workflow)=(cur.owner,cur.workflow)
 WHERE cur.owner=$1 AND cur.id=$2 AND p.workflow_step<cur.workflow_step AND p.state<>$3)`, r.Owner, r.ID, WorkflowReceiptState(plan.Completion)).Scan(&ready)
	}
	if err != nil || !ready || recovering {
		return ready, err
	}
	return s.deps.WorkflowEvidenceCurrent(ctx, tx, r.Owner, plan)
}

// WorkflowReceiptState returns the expected terminal success state for a workflow completion mode.
func WorkflowReceiptState(completion string) string {
	if completion == "coding_reports" {
		return "observed"
	}
	return "verified"
}

// AdvanceWorkflow queues newly unblocked workflow steps or finalizes linked task state.
func AdvanceWorkflow(ctx context.Context, tx pgx.Tx, r tools.RunRecord) error {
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
 ORDER BY cur.workflow_step`, r.Owner, r.Workflow, WorkflowReceiptState(completion))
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
				return ExpireWorkflowSteps(ctx, tx, r, "")
			}
			for _, next := range ready {
				if err := QueueWorkflowStep(ctx, tx, r.Owner, r.Workflow, next, "queued"); err != nil {
					return err
				}
			}
			return nil
		}
		if expired {
			return ExpireWorkflowSteps(ctx, tx, r, "")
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
			return ExpireWorkflowSteps(ctx, tx, r, "")
		}
		return QueueWorkflowStep(ctx, tx, r.Owner, r.Workflow, next, "queued")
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

// PropagateWorkflowStop cancels downstream DAG steps whose prerequisite run ended non-successfully.
func PropagateWorkflowStop(ctx context.Context, tx pgx.Tx, r tools.RunRecord, terminalState string) error {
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

// ExpireWorkflowSteps marks unstarted approval/queued workflow runs expired and deactivates their jobs.
func ExpireWorkflowSteps(ctx context.Context, tx pgx.Tx, r tools.RunRecord, queued string) error {
	_, err := tx.Exec(ctx, `WITH expired AS(UPDATE runs SET state='expired'
 WHERE owner=$1 AND workflow=$2 AND (state='approval' OR (state='queued' AND (id=nullif($3,'')::uuid OR EXISTS(SELECT 1 FROM workflows w WHERE w.owner=$1 AND w.id=$2 AND w.dag))))
 RETURNING id),
 stopped AS(UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND kind='run' AND target IN(SELECT id FROM expired))
 INSERT INTO run_events(owner,run,stage,data) SELECT $1,id,'expired','{}' FROM expired`, r.Owner, r.Workflow, queued)
	return err
}

// FileError builds a non-retryable StepOutcome paired with the target run state.
func FileError(state, message string) (StepOutcome, string) {
	return StepOutcome{Result: map[string]any{"error": message, "retryable": false}}, state
}

// ExecuteFileRun runs the atomic staging and application loop for approved file.* workflow steps.
func (s *Service) ExecuteFileRun(ctx context.Context, j core.Job, r tools.RunRecord) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if r.Payload.File == nil || !tools.WorkflowAllowed(r.Tool) {
		result, state := FileError("failed", "Invalid approved file action")
		return s.deps.FinishRun(ctx, j, r, state, result)
	}
	for {
		tx, err := s.deps.DB.Begin(ctx)
		if err != nil {
			return err
		}
		done, err := s.FileRunTransaction(ctx, tx, j, &r)
		_ = tx.Rollback(ctx)
		if done || err != nil {
			return err
		}
	}
}

// FileRunTransaction executes one atomic staging or application phase inside tx under the owner lock.
func (s *Service) FileRunTransaction(ctx context.Context, tx pgx.Tx, j core.Job, r *tools.RunRecord) (bool, error) {
	if err := core.LockOwner(ctx, tx, r.Owner); err != nil {
		return true, err
	}
	var live, cancelled, expired, connected bool
	var cfg core.ConnectionConfig
	err := tx.QueryRow(ctx, `SELECT w.cancelled_at IS NOT NULL,w.expires_at<=clock_timestamp(),
 EXISTS(SELECT 1 FROM jobs WHERE id=$3 AND lease_token=$4 AND active AND lease_until>now()),
 c.status='connected',c.config
 FROM runs r JOIN workflows w ON (r.owner,r.workflow)=(w.owner,w.id)
 JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id) AND c.provider='files'
 WHERE r.owner=$1 AND r.id=$2 AND r.state='executing'`, r.Owner, r.ID, j.ID, j.Lease).Scan(&cancelled, &expired, &live, &connected, &cfg)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !live {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	finish := func(ex *FileExecution, result StepOutcome, state string) (bool, error) {
		if state == "expired" {
			if err := ExpireWorkflowSteps(ctx, tx, *r, ""); err != nil {
				return true, err
			}
		}
		if err := s.deps.FinalizeRun(ctx, tx, j, *r, state, result); err != nil {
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
			ex.Cleanup(*r, state)
		}
		return true, nil
	}
	p := r.Payload.File
	c := core.Connection{Owner: r.Owner, Config: cfg}
	if connected {
		c.Status = "connected"
	}
	if !FileWritable(c, p.Path, tools.FileDestructive(r.Tool)) || p.Grant != cfg.WriteGrant ||
		p.Destination != "" && !FileWritable(c, p.Destination, false) {
		result, state := FileError(core.StageFor(r.Ref != ""), "File permissions changed. Review the actual path before preparing another action.")
		return finish(nil, result, state)
	}
	allowed, err := s.WorkflowRunPermission(ctx, tx, *r, r.Ref != "")
	if err != nil || !allowed {
		result, state := FileError(core.StageFor(r.Ref != ""), "Workflow approval or evidence changed")
		return finish(nil, result, state)
	}
	if r.Ref == "" && expired && !cancelled {
		result, state := FileError("expired", "Approval expired before the file operation")
		return finish(nil, result, state)
	}
	ex, err := OpenFileExecution(*r)
	if err != nil {
		result, state := FileError(core.StageFor(r.Ref != ""), "The approved directory changed or is unavailable")
		return finish(nil, result, state)
	}
	defer ex.Close()
	policyChanged := false
	if r.Automatic && !cancelled {
		policy, err := core.CurrentApprovalPolicy(ctx, tx, r.Owner)
		if err != nil {
			return true, err
		}
		policyChanged = !s.deps.PolicyAllowsStep(policy, r.Tool)
	}
	if r.Ref == "" && policyChanged {
		result, state := FileError("failed", core.ErrAutomaticApprovalChanged.Error())
		return finish(ex, result, state)
	}
	if r.Ref == "" && !cancelled {
		ref, err := ex.StageFile(*r)
		if err != nil {
			result, state := FileError("failed", "Could not stage the file. Verify the reviewed version and directory permissions.")
			return finish(ex, result, state)
		}
		if _, err = tx.Exec(ctx, `UPDATE runs SET provider_ref=$3 WHERE owner=$1 AND id=$2`, r.Owner, r.ID, ref); err != nil {
			return true, err
		}
		r.Ref = ref
		return false, tx.Commit(ctx)
	}
	result, state := ex.Apply(*r, !cancelled && !expired && !policyChanged)
	if state == "cancelled" && !cancelled {
		if expired {
			result, state = FileError("expired", "Approval expired before the file operation")
		} else if policyChanged {
			result, state = FileError("failed", core.ErrAutomaticApprovalChanged.Error())
		}
	}
	return finish(ex, result, state)
}

// WorkflowSubmitted records whether an external provider submission received a confirmed receipt.
func (s *Service) WorkflowSubmitted(ctx context.Context, j core.Job, r tools.RunRecord, ref string, accepted bool) error {
	stage := "submission_attempted"
	if accepted {
		stage = "provider_confirmed"
	}
	_, err := s.deps.DB.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data)
 SELECT $1,$2,$3,jsonb_build_object('receipt',$4::text)
 WHERE EXISTS(SELECT 1 FROM jobs WHERE id=$5 AND lease_token=$6 AND active)`, r.Owner, r.ID, stage, ref, j.ID, j.Lease)
	return err
}

// UpdateWorkflowSyncReceipts marks verified file/calendar/github workflow outcomes as synchronized after sync observes them.
func UpdateWorkflowSyncReceipts(ctx context.Context, tx pgx.Tx, c core.Connection, cursor []byte) error {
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

// WorkflowFocusHTTP serves GET /api/focus ranking active open tasks by urgency and dependencies.
func (s *Service) WorkflowFocusHTTP(w http.ResponseWriter, r *http.Request, owner string) {
	core.QueryJSON(r.Context(), s.deps.DB, w, `WITH active AS (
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
 ORDER BY score DESC,due_at NULLS LAST,updated_at DESC,id LIMIT 8)q`, owner)
}
