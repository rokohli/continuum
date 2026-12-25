CREATE OR REPLACE VIEW workflow_status AS
 SELECT w.owner,w.id,
 CASE
 WHEN w.cancelled_at IS NOT NULL AND bool_or(
  r.state='uncertain' AND r.workflow_retries<2
  AND r.reviewed_account<>'' AND c.status='connected' AND coalesce(c.provider IN('gmail','calendar','github'),false)
  AND (c.provider<>'github' OR r.payload ?& ARRAY['repositoryId','repositoryOwnerId'])
 ) THEN 'waiting'
 WHEN w.cancelled_at IS NOT NULL AND bool_or(r.state='executing' OR
  (w.completion='coding_reports' AND r.state='cancelled' AND r.started_at IS NOT NULL AND r.outcome='{}'::jsonb)) THEN 'cancelling'
 WHEN w.cancelled_at IS NOT NULL THEN 'cancelled'
 WHEN count(r.id)<>w.step_count THEN
   CASE WHEN bool_or(r.state='verified' OR w.completion='coding_reports' AND r.state='observed') THEN 'partially_completed' ELSE 'failed' END
 WHEN w.completion='coding_reports' AND bool_and(r.state='observed') THEN 'reports_ready'
 WHEN bool_and(r.state='verified') THEN 'completed'
 WHEN w.approved_at IS NULL THEN CASE WHEN w.expires_at<=now() THEN 'expired' ELSE 'awaiting_approval' END
 WHEN bool_or(r.state='uncertain') THEN 'waiting'
 WHEN bool_or(r.state IN('executing','queued')) THEN 'running'
 WHEN bool_or(r.state IN('failed','expired','cancelled')) THEN
   CASE WHEN bool_or(r.state='verified' OR w.completion='coding_reports' AND r.state='observed') THEN 'partially_completed' ELSE 'failed' END
 ELSE 'failed' END AS state
 FROM workflows w
 LEFT JOIN runs r ON (r.owner,r.workflow)=(w.owner,w.id)
 LEFT JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id)
 GROUP BY w.owner,w.id;
