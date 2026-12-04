package main

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

const archivedMailReason = "Mail suggestion retired after checking for an actionable request"

// Reconcile only inferred records. User decisions and approved proposals stay intact.
func reconcileActivity(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT u.id FROM users u WHERE EXISTS(
 SELECT 1 FROM connections c WHERE c.owner=u.id AND c.provider='gmail')
 OR EXISTS(SELECT 1 FROM workflows w WHERE w.owner=u.id AND w.automatic
 AND w.approved_at IS NULL AND w.cancelled_at IS NULL AND w.expires_at>now()) ORDER BY u.id FOR UPDATE`); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT s.id,s.title,s.body,s.occurred_at,s.metadata
 FROM sources s WHERE s.kind='mail' AND NOT s.suppressed AND (
 EXISTS(SELECT 1 FROM task_evidence e JOIN tasks t ON (t.owner,t.id)=(e.owner,e.task)
 WHERE (e.owner,e.source)=(s.owner,s.id) AND t.origin='gmail' AND t.status IN('suggested','waiting'))
 OR EXISTS(SELECT 1 FROM proactive_suggestions p WHERE (p.owner,p.source)=(s.owner,s.id) AND p.dismissed_at IS NULL))`)
	if err != nil {
		return err
	}
	invalid := []string{}
	for rows.Next() {
		var s source
		s.Kind = "mail"
		var raw []byte
		if err = rows.Scan(&s.ID, &s.Title, &s.Body, &s.At, &raw); err != nil {
			rows.Close()
			return err
		}
		if err = json.Unmarshal(raw, &s.Meta); err != nil {
			rows.Close()
			return err
		}
		// The migration concerns classification, independent of whether the mail was since answered.
		s.Meta.Answered = false
		if mailRequest.MatchString(s.Body) && discover(s, "UTC") == nil {
			invalid = append(invalid, s.ID)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH invalid AS MATERIALIZED (SELECT id::uuid FROM unnest($1::text[]) AS ids(id)),
 retired_tasks AS (
 UPDATE tasks t SET status='historical_candidate',mail_actionable=false,updated_at=now()
 WHERE t.origin='gmail' AND t.status IN('suggested','waiting')
 AND EXISTS(SELECT 1 FROM task_evidence e JOIN invalid ON invalid.id=e.source WHERE (e.owner,e.task)=(t.owner,t.id))
 AND NOT EXISTS(SELECT 1 FROM task_evidence e WHERE (e.owner,e.task)=(t.owner,t.id) AND NOT EXISTS(SELECT 1 FROM invalid WHERE invalid.id=e.source))
 AND NOT EXISTS(SELECT 1 FROM task_events e WHERE (e.owner,e.task)=(t.owner,t.id)
 AND e.reason IN('Created by user','Updated by user','Confirmed in briefing'))
 RETURNING t.owner,t.id
 ), task_history AS (
 INSERT INTO task_events(owner,task,status,reason) SELECT owner,id,'historical_candidate',$2 FROM retired_tasks
 ), retired_suggestions AS (
 UPDATE proactive_suggestions p SET key='retired:'||p.id,expires_at=least(p.expires_at,now()),false_positive=true
 FROM invalid WHERE p.source=invalid.id AND p.dismissed_at IS NULL AND p.accepted_at IS NULL AND p.key NOT LIKE 'retired:%'
 RETURNING p.owner,p.workflow
 ), invalidated_memories AS (
 UPDATE memories m SET invalidated_at=now() FROM invalid WHERE m.source=invalid.id
 AND m.category='operational' AND m.provenance='inference' AND m.extractor='rules/1' AND m.invalidated_at IS NULL
 ), duplicate_acks AS (
 SELECT w.owner,w.id,row_number() OVER (
 PARTITION BY w.owner,r.connection,r.payload->>'thread',lower(r.payload->>'to'),r.payload->>'body'
 ORDER BY (p.id IS NULL OR visible.id IS NOT NULL) DESC,w.created_at DESC,w.id DESC
 ) AS preference
 FROM workflows w JOIN runs r ON (r.owner,r.workflow)=(w.owner,w.id)
 LEFT JOIN proactive_suggestions p ON (p.owner,p.workflow)=(w.owner,w.id)
 LEFT JOIN proactive_current visible ON (visible.owner,visible.id)=(p.owner,p.id)
 WHERE w.automatic AND w.step_count=1 AND w.approved_at IS NULL AND w.cancelled_at IS NULL AND w.expires_at>now()
 AND r.tool='email.draft' AND r.state='approval' AND r.payload->>'thread'<>''
 AND NOT EXISTS(SELECT 1 FROM retired_suggestions retired WHERE (retired.owner,retired.workflow)=(w.owner,w.id))
 ), obsolete AS (
 SELECT owner,workflow AS id,$2 AS reason FROM retired_suggestions WHERE workflow IS NOT NULL
 UNION ALL SELECT owner,id,'Duplicate prepared acknowledgment' FROM duplicate_acks WHERE preference>1
 ), retired_workflows AS (
 UPDATE workflows w SET expires_at=least(w.expires_at,now()) FROM obsolete
 WHERE (w.owner,w.id)=(obsolete.owner,obsolete.id) AND w.automatic AND w.approved_at IS NULL AND w.cancelled_at IS NULL
 RETURNING w.owner,w.id,obsolete.reason
 ), retired_runs AS (
 UPDATE runs r SET state='expired' FROM retired_workflows w
 WHERE (r.owner,r.workflow)=(w.owner,w.id) AND r.state='approval' RETURNING r.owner,r.id,w.reason
 )
 INSERT INTO run_events(owner,run,stage,data)
 SELECT owner,id,'expired',jsonb_build_object('reason',reason) FROM retired_runs`, invalid, archivedMailReason)
	return err
}
