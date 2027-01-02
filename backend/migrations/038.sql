-- P1-22 Slice 3: Persist owner-scoped browser_observations and introduce waiting run state
-- (preserving legacy owner_takeover_required compatibility for previously paused runs).

CREATE TABLE IF NOT EXISTS browser_observations (
 owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 inspect_run_id uuid NOT NULL,
 host_id uuid NOT NULL,
 profile_id text NOT NULL,
 origin text NOT NULL,
 normalized_url text NOT NULL,
 dom_hash text NOT NULL CHECK (dom_hash ~ '^[0-9a-f]{64}$'),
 policy_version integer NOT NULL CHECK (policy_version > 0),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 PRIMARY KEY (owner, inspect_run_id),
 FOREIGN KEY (owner, inspect_run_id) REFERENCES runs(owner, id) ON DELETE CASCADE,
 FOREIGN KEY (owner, host_id) REFERENCES computer_use_hosts(owner, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS browser_observations_owner_expires ON browser_observations(owner, expires_at);

ALTER TABLE runs DROP CONSTRAINT IF EXISTS runs_state_check;
ALTER TABLE runs ADD CONSTRAINT runs_state_check
 CHECK(state IN ('approval','queued','executing','verified','observed','uncertain','failed','rejected','cancelled','expired','waiting','owner_takeover_required'));

UPDATE runs
 SET state = 'waiting',
     outcome = jsonb_set(coalesce(outcome, '{}'::jsonb), '{takeoverRequired}', 'true'::jsonb, true)
 WHERE state = 'owner_takeover_required';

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
 WHEN bool_or(r.state IN('uncertain','waiting','owner_takeover_required')) THEN 'waiting'
 WHEN bool_or(r.state IN('executing','queued')) THEN 'running'
 WHEN bool_or(r.state IN('failed','expired','cancelled')) THEN
   CASE WHEN bool_or(r.state='verified' OR w.completion='coding_reports' AND r.state='observed') THEN 'partially_completed' ELSE 'failed' END
 ELSE 'failed' END AS state
 FROM workflows w
 LEFT JOIN runs r ON (r.owner,r.workflow)=(w.owner,w.id)
 LEFT JOIN connections c ON (r.owner,r.connection)=(c.owner,c.id)
 GROUP BY w.owner,w.id;
