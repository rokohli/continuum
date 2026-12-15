CREATE TABLE assistant_threads (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 title text NOT NULL,
 project uuid,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(owner,id),
 FOREIGN KEY(owner,project) REFERENCES entities(owner,id) ON DELETE SET NULL (project)
);
CREATE INDEX assistant_threads_owner_updated_idx ON assistant_threads(owner,updated_at DESC,id);

ALTER TABLE home_turns ADD COLUMN thread_id uuid;
ALTER TABLE home_turns ADD CONSTRAINT home_turns_owner_thread_fk
 FOREIGN KEY(owner,thread_id) REFERENCES assistant_threads(owner,id) ON DELETE CASCADE;
CREATE INDEX home_turns_owner_thread_idx ON home_turns(owner,thread_id,id DESC);

WITH legacy AS (
 INSERT INTO assistant_threads(owner,title,created_at,updated_at)
 SELECT owner,'Conversation',min(created_at),max(created_at) FROM home_turns GROUP BY owner
 RETURNING id,owner
)
UPDATE home_turns t SET thread_id=legacy.id FROM legacy WHERE t.owner=legacy.owner;

CREATE INDEX run_events_coding_phase_idx ON run_events(owner,run,id DESC)
 WHERE stage='provider' AND data ? 'phase';
