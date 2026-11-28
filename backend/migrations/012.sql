CREATE TABLE proactive_monitor (
 owner uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
 config jsonb NOT NULL,
 cursor bigint NOT NULL DEFAULT 0,
 next_scan timestamptz NOT NULL DEFAULT now(),
 last_scan timestamptz,
 inspected bigint NOT NULL DEFAULT 0,
 duplicates bigint NOT NULL DEFAULT 0,
 processing_ms bigint NOT NULL DEFAULT 0,
 scans bigint NOT NULL DEFAULT 0
);
CREATE INDEX proactive_monitor_due ON proactive_monitor(next_scan) WHERE config->>'enabled'='true';
CREATE INDEX source_events_owner_cursor ON source_events(owner,id);
CREATE INDEX sources_calendar_window ON sources(owner,occurred_at) WHERE kind='event' AND NOT suppressed;

CREATE TABLE proactive_suggestions (
 id uuid NOT NULL DEFAULT gen_random_uuid(),
 owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 key text NOT NULL,
 provider text NOT NULL,
 source uuid,
 related uuid,
 task uuid,
 source_hash text NOT NULL DEFAULT '',
 related_hash text NOT NULL DEFAULT '',
 reason text NOT NULL,
 confidence int NOT NULL,
 due_at timestamptz,
 observed_at timestamptz NOT NULL,
 shown_at timestamptz,
 accepted_at timestamptz,
 dismissed_at timestamptz,
 false_positive boolean NOT NULL DEFAULT false,
 snoozed_until timestamptz,
 workflow uuid,
 PRIMARY KEY(owner,id),
 UNIQUE(owner,key),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE SET NULL (source),
 FOREIGN KEY(owner,related) REFERENCES sources(owner,id) ON DELETE SET NULL (related),
 FOREIGN KEY(owner,task) REFERENCES tasks(owner,id) ON DELETE SET NULL (task),
 FOREIGN KEY(owner,workflow) REFERENCES workflows(owner,id) ON DELETE SET NULL (workflow)
);
CREATE INDEX proactive_suggestions_shown ON proactive_suggestions(owner,shown_at) WHERE shown_at IS NOT NULL;
CREATE UNIQUE INDEX proactive_suggestions_workflow ON proactive_suggestions(owner,workflow) WHERE workflow IS NOT NULL;

CREATE INDEX task_events_confirmation ON task_events(owner,task)
 WHERE status IN('open','in_progress','blocked','waiting','awaiting_review')
 AND reason IN('Created by user','Updated by user','Confirmed in briefing');

CREATE VIEW proactive_confirmed_tasks AS
 SELECT t.* FROM tasks t
 WHERE t.origin<>'demo' AND t.status IN('open','in_progress','blocked','waiting','awaiting_review')
 AND (t.origin='manual' OR EXISTS(
  SELECT 1 FROM task_events e WHERE (e.owner,e.task)=(t.owner,t.id)
  AND e.status IN('open','in_progress','blocked','waiting','awaiting_review')
  AND e.reason IN('Created by user','Updated by user','Confirmed in briefing')
 ));

CREATE VIEW proactive_current AS
 SELECT p.*, coalesce(t.title,s.title) AS title, t.status AS task_status, s.kind AS source_kind,
        coalesce(t.project,s.metadata->>'Repository','') AS project,
        CASE WHEN EXISTS(SELECT 1 FROM proactive_confirmed_tasks confirmed WHERE (confirmed.owner,confirmed.id)=(t.owner,t.id)) THEN 'confirmed'
             WHEN p.reason IN('calendar_conflict','calendar_deadline','file_note') THEN 'informational'
             ELSE 'likely' END AS classification
 FROM proactive_suggestions p JOIN proactive_monitor m USING(owner)
 LEFT JOIN sources s ON (s.owner,s.id)=(p.owner,p.source)
 LEFT JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN sources rel ON (rel.owner,rel.id)=(p.owner,p.related)
 LEFT JOIN connections rc ON (rc.owner,rc.id)=(rel.owner,rel.connection)
 LEFT JOIN tasks t ON (t.owner,t.id)=(p.owner,p.task)
 WHERE m.config->>'enabled'='true' AND m.config->'sources' ? p.provider
 AND p.dismissed_at IS NULL AND (p.snoozed_until IS NULL OR p.snoozed_until<=now())
 AND p.confidence >= (m.config->>'confidence')::int
 AND (p.provider='tasks' AND (t.origin='manual' OR m.config->'sources' ? t.origin)
   OR c.status='connected' AND NOT s.suppressed AND s.content_hash=p.source_hash)
 AND (p.related_hash='' OR (rc.status='connected' AND NOT rel.suppressed AND rel.content_hash=p.related_hash))
 AND (p.task IS NULL OR t.status NOT IN('dismissed','completed','historical_candidate'))
 AND CASE p.reason
  WHEN 'task_blocked' THEN t.id IS NOT NULL AND (t.status='blocked' OR (t.status IN('open','in_progress','waiting','awaiting_review') AND EXISTS(
   SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
   WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed')))
  WHEN 'task_stalled' THEN t.status IN('open','in_progress','waiting','awaiting_review') AND t.updated_at<=now()-interval '7 days'
  WHEN 'task_due' THEN t.status IN('open','in_progress','waiting','awaiting_review','blocked') AND t.due_at IS NOT DISTINCT FROM p.due_at
  WHEN 'task_priority' THEN t.status IN('open','in_progress','waiting','awaiting_review','blocked') AND t.priority=1
  WHEN 'calendar_conflict' THEN p.due_at BETWEEN now() AND now()+interval '7 days'
  WHEN 'calendar_deadline' THEN p.due_at BETWEEN now() AND now()+interval '7 days'
  WHEN 'mail_reply' THEN s.occurred_at>=now()-interval '7 days' AND coalesce(t.status,'suggested')<>'waiting'
  WHEN 'mail_commitment' THEN s.occurred_at>=now()-interval '7 days' AND coalesce(t.status,'suggested')<>'waiting'
  WHEN 'mail_followup' THEN s.occurred_at BETWEEN now()-interval '7 days' AND now()-interval '2 days'
  ELSE coalesce(t.status,'suggested')<>'waiting' OR p.reason='mail_followup'
 END
 AND (p.provider<>'gmail' OR NOT EXISTS(
   SELECT 1 FROM sources later WHERE later.owner=s.owner AND later.connection=s.connection AND later.kind='mail'
   AND NOT later.suppressed AND later.metadata->>'Thread'=nullif(s.metadata->>'Thread','')
   AND NOT coalesce((later.metadata->>'SkipMailSuggestions')::boolean,false)
   AND (later.occurred_at,later.id)>(s.occurred_at,s.id)
 ))
 AND (p.provider<>'gmail' OR NOT EXISTS(
   SELECT 1 FROM task_evidence e JOIN sources issue ON (issue.owner,issue.id)=(e.owner,e.source)
   WHERE (e.owner,e.task)=(p.owner,p.task) AND NOT issue.suppressed AND issue.kind IN('issue','pull') AND issue.metadata->>'State'='closed'
 ));
