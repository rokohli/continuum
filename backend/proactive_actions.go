package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

func recordProactiveTasks(ctx context.Context, tx pgx.Tx, owner string, trial bool) error {
	_, err := tx.Exec(ctx, `WITH signals AS (
 SELECT t.id,t.due_at,CASE WHEN t.status='blocked' OR EXISTS(
 SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed') THEN 'task_blocked'
 WHEN t.due_at<=now()+interval '7 days' THEN 'task_due'
 WHEN t.updated_at<=now()-interval '7 days' THEN 'task_stalled'
 WHEN t.priority=1 THEN 'task_priority' END AS reason
 FROM proactive_confirmed_tasks t JOIN proactive_live_tasks live USING(owner,id) WHERE t.owner=$1
 )
 INSERT INTO proactive_suggestions(owner,key,provider,task,reason,confidence,due_at,observed_at,observation_trial)
 SELECT $1,(CASE WHEN $2 THEN 'trial:' ELSE '' END)||'task:'||id,'tasks',id,reason,100,due_at,now(),$2 FROM signals WHERE reason IS NOT NULL
 ON CONFLICT(owner,key) DO UPDATE SET reason=excluded.reason,due_at=excluded.due_at,observed_at=excluded.observed_at,
 trial_feedback_stale=proactive_suggestions.trial_feedback<>''
 WHERE proactive_suggestions.dismissed_at IS NULL AND
 (proactive_suggestions.reason,proactive_suggestions.due_at) IS DISTINCT FROM (excluded.reason,excluded.due_at)`, owner, trial)
	return err
}

func promoteProactive(ctx context.Context, tx pgx.Tx, owner string, midnight time.Time, limit int) error {
	_, err := tx.Exec(ctx, `WITH ranked AS(
 SELECT p.id,row_number() OVER(PARTITION BY coalesce(p.task,p.id) ORDER BY (p.reason='task_blocked') DESC,
 (p.shown_at IS NOT NULL) DESC,p.due_at NULLS LAST,p.confidence DESC,p.observed_at DESC,p.id) AS rank,p.due_at,p.confidence,p.observed_at,p.shown_at
 FROM proactive_current p JOIN proactive_monitor m USING(owner)
 WHERE p.owner=$1 AND p.observation_trial=coalesce(m.config->>'observationTrial'='true',false) AND p.accepted_at IS NULL AND p.trial_feedback<>'useful'
 AND NOT EXISTS(SELECT 1 FROM proactive_suggestions prior WHERE prior.owner=p.owner AND prior.task=p.task AND prior.observation_trial=p.observation_trial AND (prior.dismissed_at IS NOT NULL OR prior.snoozed_until>now()))
 ), fresh AS (
 SELECT id FROM ranked WHERE rank=1 AND shown_at IS NULL
 ORDER BY due_at NULLS LAST,confidence DESC,observed_at DESC,id
 LIMIT greatest(0,$3-(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND shown_at>=$2 AND observation_trial=(SELECT coalesce(config->>'observationTrial'='true',false) FROM proactive_monitor WHERE owner=$1)))
 )
 UPDATE proactive_suggestions SET shown_at=now() WHERE owner=$1 AND id IN(SELECT id FROM fresh)`, owner, midnight, limit)
	return err
}

const observationFeedbackRevision = `encode(sha256(convert_to(jsonb_build_array(
 p.id,p.observed_at AT TIME ZONE 'UTC',p.source,p.source_hash,p.related,p.related_hash,p.task,p.reason,
 p.due_at AT TIME ZONE 'UTC',p.title,p.project,p.task_status,p.prior_schedule)::text,'UTF8')),'hex')`

const observationRatingRevision = `encode(sha256(convert_to(jsonb_build_array(
 p.id,p.trial_feedback,p.trial_feedback_at AT TIME ZONE 'UTC',p.trial_feedback_stale)::text,'UTF8')),'hex')`

func (a *app) proactiveBriefing(w http.ResponseWriter, r *http.Request) {
	var response, ratings json.RawMessage
	err := a.db.QueryRow(r.Context(), `WITH ranking AS (
 SELECT config->>'enabled'='true' AND config->>'personalizeHome'='true'
 AND coalesce(config->>'observationTrial','false')<>'true' AS active
 FROM proactive_monitor WHERE owner=$1
 ), listed AS (
 SELECT DISTINCT ON (coalesce(p.task,p.id)) p.id,p.title,p.reason,p.provider,p.classification,p.confidence,p.due_at,p.source,p.related,
 p.task,p.task_status,p.accepted_at,p.project,p.observation_trial,p.trial_feedback,p.prior_schedule,p.shown_at,
 CASE WHEN p.observation_trial THEN `+observationFeedbackRevision+` END AS feedback_revision,
 CASE WHEN (SELECT active FROM ranking) THEN (p.due_at IS NULL AND p.workflow IS NULL AND p.accepted_at IS NULL AND NOT p.observation_trial
 AND p.reason IN('mail_reply','mail_followup','github_attention','file_note','task_stalled','task_priority')
 AND NOT EXISTS(SELECT 1 FROM tasks t WHERE (t.owner,t.id)=(p.owner,p.task)
 AND (t.due_at IS NOT NULL OR t.status='blocked' OR EXISTS(
 SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed')))) ELSE false END AS ranking_eligible,
 (SELECT s.metadata->>'FilePath' FROM sources s WHERE (s.owner,s.id)=(p.owner,p.source)) AS file_path,
 CASE WHEN wf.expires_at>now() AND wf.approved_at IS NULL AND wf.cancelled_at IS NULL AND (p.source IS NULL OR wf.source_hash=p.source_hash)
 AND (wf.task IS NULL OR EXISTS(SELECT 1 FROM tasks t WHERE (t.owner,t.id)=(wf.owner,wf.task)
 AND t.updated_at=wf.task_version AND t.status IN('open','in_progress','waiting','awaiting_review')))
 THEN p.workflow END AS workflow
 FROM proactive_current p JOIN proactive_monitor m USING(owner) LEFT JOIN workflows wf ON (wf.owner,wf.id)=(p.owner,p.workflow)
 WHERE p.owner=$1 AND (p.observation_trial=coalesce(m.config->>'observationTrial'='true',false) OR p.workflow IS NOT NULL)
 AND (p.shown_at IS NOT NULL OR p.workflow IS NOT NULL)
 AND NOT EXISTS(SELECT 1 FROM proactive_suggestions prior WHERE prior.owner=p.owner AND prior.task=p.task AND prior.observation_trial=p.observation_trial AND (prior.dismissed_at IS NOT NULL OR prior.snoozed_until>now()))
 ORDER BY coalesce(p.task,p.id),(p.reason='task_blocked') DESC,(wf.id IS NOT NULL AND wf.expires_at>now() AND wf.approved_at IS NULL AND wf.cancelled_at IS NULL) DESC,p.due_at NULLS LAST,p.confidence DESC,p.observed_at DESC,p.id
 ), notifications AS (
 SELECT EXISTS(
 SELECT 1 FROM proactive_current p JOIN proactive_monitor m USING(owner) JOIN users u ON u.id=p.owner
 WHERE p.owner=$1 AND p.observation_trial=coalesce(m.config->>'observationTrial'='true',false) AND p.id IN(SELECT id FROM listed) AND m.config->>'notifications'='true' AND p.accepted_at IS NULL
 AND p.trial_feedback<>'useful' AND p.shown_at >= date_trunc('day',now(),coalesce(u.settings->>'timezone','America/Los_Angeles'))
 AND NOT (CASE
 WHEN m.config->>'quietStart'>m.config->>'quietEnd' THEN local.clock>=m.config->>'quietStart' OR local.clock<m.config->>'quietEnd'
 ELSE local.clock>=m.config->>'quietStart' AND local.clock<m.config->>'quietEnd' END)
 ) AS present
 FROM (SELECT to_char(now() AT TIME ZONE coalesce((SELECT settings->>'timezone' FROM users WHERE id=$1),'America/Los_Angeles'),'HH24:MI') AS clock) local
 )
 SELECT jsonb_build_object(
 'enabled',coalesce((SELECT config->>'enabled'='true' FROM proactive_monitor WHERE owner=$1),false),
 'lastScan',(SELECT last_scan FROM proactive_monitor WHERE owner=$1),
 'mode',coalesce((SELECT config->>'mode' FROM proactive_monitor WHERE owner=$1),'observe'),
 'unhealthy',coalesce((SELECT config->>'enabled'='true' AND (
   next_scan<now()-interval '5 minutes' OR EXISTS(SELECT 1 FROM jobs j
   WHERE j.owner=$1 AND j.kind='proactive' AND j.error<>'' AND j.created_at>=coalesce(m.last_scan,'-infinity')))
   FROM proactive_monitor m WHERE owner=$1),false),
 'notify',(SELECT present FROM notifications),
 'suggestions',coalesce((SELECT jsonb_agg(to_jsonb(q) ORDER BY q.due_at NULLS LAST,q.confidence DESC,q.id) FROM (
 SELECT * FROM listed ORDER BY due_at NULLS LAST,confidence DESC,id LIMIT 20) q),'[]'),
 'workflows',coalesce((SELECT jsonb_agg(to_jsonb(q) ORDER BY q.created_at DESC) FROM (
 SELECT w.id,w.goal,w.task,w.source,w.created_at FROM workflows w WHERE w.owner=$1 AND w.approved_at IS NULL AND w.cancelled_at IS NULL
 AND w.expires_at>now() AND NOT EXISTS(SELECT 1 FROM proactive_suggestions p WHERE (p.owner,p.workflow)=(w.owner,w.id))
 ORDER BY w.created_at DESC LIMIT 10) q),'[]')),
 CASE WHEN (SELECT active FROM ranking) THEN (SELECT coalesce(jsonb_agg(to_jsonb(rating) ORDER BY rated_at DESC,id),'[]') FROM (`+observationRatingRows+`) rating)
 ELSE '[]'::jsonb END`, uid(r)).Scan(&response, &ratings)
	if err == nil && string(ratings) != "[]" {
		response, err = personalizeBriefing(response, ratings)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, response)
}

func personalizeBriefing(response, history json.RawMessage) (json.RawMessage, error) {
	var ratings []observationRating
	if err := json.Unmarshal(history, &ratings); err != nil || len(ratings) < 3 {
		return response, err
	}
	var briefing map[string]json.RawMessage
	if err := json.Unmarshal(response, &briefing); err != nil {
		return nil, err
	}
	var suggestions []json.RawMessage
	if err := json.Unmarshal(briefing["suggestions"], &suggestions); err != nil {
		return nil, err
	}
	type lane struct {
		classification string
		confidence     int
	}
	type slot struct {
		index, points int
	}
	lanes := map[lane][]slot{}
	for i, raw := range suggestions {
		var suggestion struct {
			Provider, Reason, Task, Source, Classification string
			Confidence                                     int
			ShownAt                                        time.Time `json:"shown_at"`
			Eligible                                       bool      `json:"ranking_eligible"`
		}
		if err := json.Unmarshal(raw, &suggestion); err != nil {
			return nil, err
		}
		if !suggestion.Eligible || suggestion.ShownAt.IsZero() {
			continue
		}
		subject := suggestion.Task
		if subject == "" {
			subject = suggestion.Source
		}
		points, reason := observationFeedbackAdjustment(observationPriorityCandidate{
			provider: suggestion.Provider, reason: suggestion.Reason, subject: subject, shownAt: suggestion.ShownAt,
		}, ratings)
		key := lane{suggestion.Classification, suggestion.Confidence}
		lanes[key] = append(lanes[key], slot{i, points})
		if points != 0 {
			var annotated map[string]json.RawMessage
			if err := json.Unmarshal(raw, &annotated); err != nil {
				return nil, err
			}
			annotated["ranking_reason"], _ = json.Marshal(reason)
			annotated["baseline_rank"], _ = json.Marshal(i + 1)
			suggestions[i], _ = json.Marshal(annotated)
		}
	}
	ordered := slices.Clone(suggestions)
	for _, baseline := range lanes {
		changed := slices.Clone(baseline)
		slices.SortStableFunc(changed, func(a, b slot) int { return cmp.Compare(b.points, a.points) })
		for i, from := range changed {
			ordered[baseline[i].index] = suggestions[from.index]
		}
	}
	briefing["suggestions"], _ = json.Marshal(ordered)
	return json.Marshal(briefing)
}

func (a *app) proactiveFeedbackHistory(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(rating) ORDER BY rating.shown_at DESC,rating.id),'[]') FROM (
 SELECT p.id,p.provider,p.reason,p.trial_feedback,p.trial_feedback_at,p.shown_at,
 `+observationRatingRevision+` AS rating_revision,
 CASE WHEN live.id IS NOT NULL AND NOT p.trial_feedback_stale THEN coalesce(s.title,t.title,'') ELSE '' END AS title
 FROM proactive_suggestions p
 LEFT JOIN proactive_live_evidence live USING(owner,id)
 LEFT JOIN sources s ON (s.owner,s.id)=(p.owner,p.source) AND NOT s.suppressed AND s.content_hash=p.source_hash
 LEFT JOIN tasks t ON (t.owner,t.id)=(p.owner,p.task)
 WHERE p.owner=$1 AND p.observation_trial AND p.shown_at IS NOT NULL AND p.trial_feedback<>''
 ORDER BY p.shown_at DESC,p.id LIMIT 50 OFFSET $2) rating`, uid(r), queryOffset(r))
}

func (a *app) proactiveFeedback(w http.ResponseWriter, r *http.Request) {
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	var input struct{ Decision, Revision, RatingRevision string }
	if !decode(w, r, &input) {
		return
	}
	if !uuidRE.MatchString(id) {
		fail(w, 404, "Suggestion not found")
		return
	}
	switch input.Decision {
	case "accept", "dismiss", "irrelevant", "false_positive", "snooze", "completed", "useful", "resolved", "clear":
	default:
		fail(w, 400, "Choose a valid feedback action")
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
	var task *string
	var likely, trial bool
	err = tx.QueryRow(ctx, `WITH candidate AS MATERIALIZED (
 SELECT p.owner,p.id,coalesce(visible.classification='likely',false) AS likely
 FROM proactive_suggestions p LEFT JOIN (
  SELECT p.owner,p.id,p.classification,p.observation_trial,`+observationFeedbackRevision+` AS revision
  FROM proactive_current p WHERE p.owner=$1 AND p.id=$2
 ) visible ON (visible.owner,visible.id)=(p.owner,p.id)
 WHERE p.owner=$1 AND p.id=$2 AND p.shown_at IS NOT NULL
 AND (CASE WHEN $4<>'' AND $5='' THEN visible.observation_trial AND visible.revision=$4
 WHEN $5<>'' AND $4='' THEN p.observation_trial AND p.trial_feedback<>'' AND `+observationRatingRevision+`=$5
 ELSE $4='' AND $5='' AND NOT p.observation_trial AND visible.id IS NOT NULL END)
 )
 UPDATE proactive_suggestions p SET trial_feedback=CASE WHEN p.observation_trial THEN CASE WHEN $3='clear' THEN '' ELSE $3 END ELSE p.trial_feedback END,
 trial_feedback_stale=CASE WHEN p.observation_trial AND ($3='clear' OR $4<>'') THEN false ELSE p.trial_feedback_stale END,
 trial_feedback_at=CASE WHEN NOT p.observation_trial THEN p.trial_feedback_at WHEN $3='clear' THEN NULL
 WHEN p.trial_feedback<>$3 OR p.trial_feedback_at IS NULL OR p.trial_feedback_stale AND $4<>'' THEN clock_timestamp() ELSE p.trial_feedback_at END,
 accepted_at=CASE WHEN NOT p.observation_trial AND $3='accept' THEN coalesce(accepted_at,now()) ELSE accepted_at END,
 dismissed_at=CASE WHEN NOT p.observation_trial AND $3 IN('dismiss','false_positive','completed') THEN now() ELSE dismissed_at END,
 false_positive=NOT p.observation_trial AND $3='false_positive',
 snoozed_until=CASE WHEN p.observation_trial THEN snoozed_until WHEN $3='snooze' THEN now()+interval '24 hours' WHEN $3='irrelevant' THEN now()+interval '7 days' ELSE snoozed_until END
 FROM candidate WHERE (p.owner,p.id)=(candidate.owner,candidate.id)
 AND (p.observation_trial AND ($3 IN('useful','irrelevant','false_positive','resolved') OR $3='clear' AND $5<>'')
 OR NOT p.observation_trial AND $3 NOT IN('useful','resolved','clear'))
 RETURNING p.task,candidate.likely,p.observation_trial`,
		owner, id, input.Decision, input.Revision, input.RatingRevision).Scan(&task, &likely, &trial)
	if errors.Is(err, pgx.ErrNoRows) {
		if input.Revision == "" && input.RatingRevision == "" {
			var requiresRevision bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM proactive_suggestions
 WHERE owner=$1 AND id=$2 AND observation_trial AND shown_at IS NOT NULL)`, owner, id).Scan(&requiresRevision)
			if err != nil {
				internal(w, err)
				return
			}
			if requiresRevision {
				fail(w, 409, "Reload Home or Settings before rating this observation.")
				return
			}
		}
		fail(w, 409, "Suggestion or rating changed. Refresh and try again.")
		return
	}
	if err == nil && !trial && input.Decision == "accept" && task != nil && likely {
		_, err = tx.Exec(ctx, `WITH confirmed AS(UPDATE tasks SET status=CASE WHEN status='suggested' THEN 'open' ELSE status END,updated_at=now()
 WHERE owner=$1 AND id=$2 AND status IN('suggested','open','in_progress','waiting','awaiting_review','blocked') RETURNING id,status)
 INSERT INTO task_events(owner,task,status,reason) SELECT $1,id,status,'Confirmed in briefing' FROM confirmed`, owner, *task)
	}
	if err == nil && !trial && input.Decision == "completed" && task != nil {
		_, err = tx.Exec(ctx, `WITH completed AS(UPDATE tasks SET status='completed',updated_at=now()
 WHERE owner=$1 AND id=$2 AND status IN('suggested','open','in_progress','waiting','awaiting_review','blocked') RETURNING id)
 INSERT INTO task_events(owner,task,status,reason) SELECT $1,id,'completed','Marked complete in briefing' FROM completed`, owner, *task)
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

func (a *app) proactiveMetrics(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT jsonb_build_object(
 'generated',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND shown_at IS NOT NULL),
 'accepted',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND accepted_at IS NOT NULL),
 'dismissed',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND dismissed_at IS NOT NULL),
 'falsePositives',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND false_positive),
 'duplicates',coalesce((SELECT duplicates FROM proactive_monitor WHERE owner=$1),0),
 'inspected',coalesce((SELECT inspected FROM proactive_monitor WHERE owner=$1),0),
 'scans',coalesce((SELECT scans FROM proactive_monitor WHERE owner=$1),0),
 'averageLatencyMs',coalesce((SELECT processing_ms/nullif(scans,0) FROM proactive_monitor WHERE owner=$1),0),
 'workflowsApproved',(SELECT count(*) FROM workflows WHERE owner=$1 AND approved_at IS NOT NULL),
 'workflowsCompleted',(SELECT count(*) FROM workflow_status WHERE owner=$1 AND state='completed'),
 'executionFailures',(SELECT count(*) FROM run_events e JOIN runs r ON (r.owner,r.id)=(e.owner,e.run)
 WHERE e.owner=$1 AND r.workflow IS NOT NULL AND e.stage IN('failed','uncertain')),
 'modelCalls',0,'modelTokens',0,
 'trialScans',coalesce((SELECT trial_scans FROM proactive_monitor WHERE owner=$1),0),
 'trialInspected',coalesce((SELECT trial_inspected FROM proactive_monitor WHERE owner=$1),0),
 'trialBytes',coalesce((SELECT trial_bytes FROM proactive_monitor WHERE owner=$1),0),
 'trialDuplicates',coalesce((SELECT trial_duplicates FROM proactive_monitor WHERE owner=$1),0),
 'trialAverageMs',coalesce((SELECT trial_processing_ms::numeric/nullif(trial_scans,0) FROM proactive_monitor WHERE owner=$1),0),
 'trialMaxMs',coalesce((SELECT trial_max_ms FROM proactive_monitor WHERE owner=$1),0),
 'trialShown',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND observation_trial AND shown_at IS NOT NULL),
 'trialUseful',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND observation_trial AND trial_feedback='useful'),
 'trialIrrelevant',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND observation_trial AND trial_feedback='irrelevant'),
 'trialIncorrect',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND observation_trial AND trial_feedback='false_positive'),
 'trialResolved',(SELECT count(*) FROM proactive_suggestions WHERE owner=$1 AND observation_trial AND trial_feedback='resolved'),
 'proposals',(SELECT count(*) FROM workflows WHERE owner=$1 AND automatic),
 'proposalsApproved',(SELECT count(*) FROM workflows WHERE owner=$1 AND automatic AND approved_at IS NOT NULL),
 'proposalsDismissed',(SELECT count(*) FROM workflows WHERE owner=$1 AND automatic AND cancelled_at IS NOT NULL AND approved_at IS NULL),
 'averagePlanningMs',coalesce((SELECT round(avg(planning_ms)) FROM workflows WHERE owner=$1 AND automatic),0),
 'proposalsPerScan',coalesce((SELECT count(*)::numeric/nullif((SELECT scans FROM proactive_monitor WHERE owner=$1),0)
 FROM workflows WHERE owner=$1 AND automatic),0))`, uid(r))
}
