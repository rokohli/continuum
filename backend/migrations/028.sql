ALTER TABLE proactive_suggestions ADD COLUMN trial_feedback_stale boolean NOT NULL DEFAULT false;

-- Evidence can expire independently of the task or the historical feedback row.
CREATE VIEW proactive_live_tasks AS
 SELECT t.owner,t.id FROM tasks t JOIN proactive_monitor m USING(owner)
 WHERE t.origin='manual' OR (m.config->'sources' ? t.origin AND EXISTS (
  SELECT 1 FROM task_evidence e JOIN sources s ON (s.owner,s.id)=(e.owner,e.source)
  JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
  WHERE (e.owner,e.task)=(t.owner,t.id) AND NOT s.suppressed AND c.status='connected'
    AND m.config->'sources' ? c.provider
 ));

CREATE VIEW proactive_live_evidence AS
 SELECT p.owner,p.id FROM proactive_suggestions p JOIN proactive_monitor m USING(owner)
 LEFT JOIN sources s ON (s.owner,s.id)=(p.owner,p.source)
 LEFT JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN sources rel ON (rel.owner,rel.id)=(p.owner,p.related)
 LEFT JOIN connections rc ON (rc.owner,rc.id)=(rel.owner,rel.connection)
 WHERE m.config->'sources' ? p.provider
 AND (p.provider='tasks' AND p.source IS NULL AND p.source_hash='' AND EXISTS (
   SELECT 1 FROM proactive_live_tasks t WHERE (t.owner,t.id)=(p.owner,p.task)
 ) OR c.status='connected' AND NOT s.suppressed AND s.content_hash=p.source_hash AND m.config->'sources' ? c.provider)
 AND (p.related IS NULL AND p.related_hash='' OR rc.status='connected' AND NOT rel.suppressed
   AND rel.content_hash=p.related_hash AND m.config->'sources' ? rc.provider);

CREATE OR REPLACE VIEW proactive_current AS
 SELECT p.id,p.owner,p.key,p.provider,p.source,p.related,p.task,p.source_hash,p.related_hash,p.reason,
        p.confidence,p.due_at,p.observed_at,p.shown_at,p.accepted_at,p.dismissed_at,p.false_positive,p.snoozed_until,p.workflow, CASE WHEN p.observation_trial THEN coalesce(s.title,t.title) ELSE coalesce(t.title,s.title) END AS title, t.status AS task_status, s.kind AS source_kind,
        CASE WHEN NOT p.observation_trial THEN coalesce(t.project,s.metadata->>'Repository','')
             WHEN linked.matches>1 OR linked.name IS NOT NULL AND nullif(t.project,'') IS NOT NULL AND lower(t.project)<>lower(linked.name) THEN ''
             ELSE coalesce(linked.name,nullif(t.project,''),'') END AS project,
        CASE WHEN EXISTS(SELECT 1 FROM proactive_confirmed_tasks confirmed WHERE (confirmed.owner,confirmed.id)=(t.owner,t.id)) THEN 'confirmed'
             WHEN p.reason IN('calendar_conflict','calendar_deadline','calendar_moved','file_note') THEN 'informational'
             ELSE 'likely' END AS classification,p.observation_trial,
        CASE WHEN p.reason='calendar_moved' THEN s.prior_schedule END AS prior_schedule,p.expires_at,
        CASE WHEN p.trial_feedback_stale THEN '' ELSE p.trial_feedback END AS trial_feedback
 FROM proactive_suggestions p JOIN proactive_monitor m USING(owner)
 JOIN proactive_live_evidence live ON (live.owner,live.id)=(p.owner,p.id)
 LEFT JOIN sources s ON (s.owner,s.id)=(p.owner,p.source)
 LEFT JOIN tasks t ON (t.owner,t.id)=(p.owner,p.task)
 LEFT JOIN LATERAL (
  SELECT min(name) AS name,count(*) AS matches FROM (
   SELECT DISTINCT ON (lower(e.name)) e.name
   FROM source_entities se JOIN entities e ON (e.owner,e.id)=(se.owner,se.entity)
   WHERE p.observation_trial AND (se.owner,se.source)=(p.owner,p.source)
   AND e.kind IN('project','repository') AND se.relationship<>'excluded'
   AND NOT EXISTS(SELECT 1 FROM source_entities excluded WHERE (excluded.owner,excluded.source,excluded.entity)=(se.owner,se.source,se.entity)
     AND excluded.relationship='excluded')
   AND (se.relationship='confirmed' OR NOT EXISTS(SELECT 1 FROM source_entities confirmed
     WHERE (confirmed.owner,confirmed.source)=(se.owner,se.source) AND confirmed.relationship='confirmed'))
   ORDER BY lower(e.name),e.name
  ) links
 ) linked ON p.observation_trial
 WHERE (NOT p.observation_trial OR m.config->>'observationTrial'='true')
 AND (p.expires_at IS NULL OR p.expires_at>now())
 AND (NOT p.observation_trial OR p.trial_feedback_stale OR p.trial_feedback NOT IN('irrelevant','false_positive','resolved'))
 AND m.config->>'enabled'='true' AND m.config->'sources' ? p.provider
 AND p.dismissed_at IS NULL AND (p.snoozed_until IS NULL OR p.snoozed_until<=now())
 AND p.confidence >= (m.config->>'confidence')::int
 AND (NOT p.observation_trial OR p.provider<>'gmail' OR coalesce(s.metadata->>'Answered','false')='false')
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
  WHEN 'calendar_moved' THEN p.due_at BETWEEN now() AND now()+interval '14 days'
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
 AND (p.provider<>'gmail' AND NOT p.observation_trial OR NOT EXISTS(
   SELECT 1 FROM task_evidence e JOIN sources issue ON (issue.owner,issue.id)=(e.owner,e.source)
   WHERE (e.owner,e.task)=(p.owner,p.task) AND NOT issue.suppressed
   AND (NOT p.observation_trial OR EXISTS(SELECT 1 FROM connections g WHERE (g.owner,g.id)=(issue.owner,issue.connection) AND g.status='connected')) AND issue.kind IN('issue','pull') AND issue.metadata->>'State'='closed'
 ));
