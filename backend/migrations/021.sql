ALTER TABLE workflows DROP CONSTRAINT workflows_completion_check;
ALTER TABLE workflows ADD CHECK(completion IN ('','scheduled','coding_reports'));

CREATE OR REPLACE VIEW workflow_status AS
 SELECT w.owner,w.id,
 CASE
 WHEN w.cancelled_at IS NOT NULL AND w.completion='coding_reports'
  AND bool_or(r.state='cancelled' AND r.started_at IS NOT NULL AND r.outcome='{}'::jsonb) THEN 'cancelling'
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
 FROM workflows w LEFT JOIN runs r ON (r.owner,r.workflow)=(w.owner,w.id) GROUP BY w.owner,w.id;
