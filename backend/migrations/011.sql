ALTER TABLE tasks DROP CONSTRAINT tasks_status_check;
ALTER TABLE tasks ADD CONSTRAINT tasks_status_check
 CHECK(status IN ('historical_candidate','suggested','open','in_progress','waiting','awaiting_review','blocked','completed','dismissed'));

CREATE TABLE workflows (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 goal text NOT NULL,
 version int NOT NULL DEFAULT 1,
 replaces uuid,
 task uuid,
 task_version timestamptz,
 source uuid,
 source_hash text NOT NULL DEFAULT '',
 evidence jsonb NOT NULL DEFAULT '{}',
 plan_hash text NOT NULL DEFAULT '',
 approved_hash text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 approved_at timestamptz,
 cancelled_at timestamptz,
 expires_at timestamptz NOT NULL DEFAULT now()+interval '30 minutes',
 planning_ms int NOT NULL DEFAULT 0,
 model_calls int NOT NULL DEFAULT 0,
 model_tokens int,
 step_count int NOT NULL CHECK(step_count BETWEEN 1 AND 6),
 UNIQUE(owner,id),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE
);
CREATE INDEX workflows_source ON workflows(owner,source) WHERE source IS NOT NULL;
CREATE INDEX workflows_recent ON workflows(owner,created_at DESC);
CREATE INDEX workflows_task ON workflows(owner,task) WHERE task IS NOT NULL;
ALTER TABLE runs ADD COLUMN workflow uuid;
ALTER TABLE runs ADD COLUMN workflow_step int;
ALTER TABLE runs ADD COLUMN workflow_retries int NOT NULL DEFAULT 0;
ALTER TABLE runs ADD FOREIGN KEY(owner,workflow) REFERENCES workflows(owner,id) ON DELETE CASCADE;
ALTER TABLE runs ADD UNIQUE(owner,workflow,workflow_step);
ALTER TABLE runs ADD CHECK ((workflow IS NULL AND workflow_step IS NULL) OR (workflow IS NOT NULL AND workflow_step IS NOT NULL AND workflow_step BETWEEN 1 AND 6));
ALTER TABLE workflows ADD COLUMN completion text NOT NULL DEFAULT '' CHECK(completion IN ('','scheduled'));

CREATE VIEW workflow_status AS
 SELECT w.owner,w.id,
 CASE
 WHEN w.cancelled_at IS NOT NULL THEN 'cancelled'
 WHEN count(r.id)<>w.step_count THEN CASE WHEN bool_or(r.state='verified') THEN 'partially_completed' ELSE 'failed' END
 WHEN bool_and(r.state='verified') THEN 'completed'
 WHEN w.approved_at IS NULL THEN CASE WHEN w.expires_at<=now() THEN 'expired' ELSE 'awaiting_approval' END
 WHEN bool_or(r.state='uncertain') THEN 'waiting'
 WHEN bool_or(r.state IN('executing','queued')) THEN 'running'
 WHEN bool_or(r.state IN('failed','expired','cancelled')) THEN
   CASE WHEN bool_or(r.state='verified') THEN 'partially_completed' ELSE 'failed' END
 ELSE 'failed' END AS state
 FROM workflows w LEFT JOIN runs r ON (r.owner,r.workflow)=(w.owner,w.id) GROUP BY w.owner,w.id;
