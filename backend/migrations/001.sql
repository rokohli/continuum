CREATE EXTENSION IF NOT EXISTS vector;
CREATE TABLE users (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), email text UNIQUE NOT NULL,
 password text NOT NULL, settings jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sessions (
 token_hash text PRIMARY KEY, owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 expires_at timestamptz NOT NULL
);
CREATE TABLE connections (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 provider text NOT NULL CHECK (provider IN ('demo','gmail','github','calendar')),
 credential bytea, account text NOT NULL DEFAULT '', scopes text NOT NULL DEFAULT '',
 config jsonb NOT NULL DEFAULT '{}', cursor jsonb NOT NULL DEFAULT '{}',
 status text NOT NULL DEFAULT 'connected', last_sync timestamptz, next_sync timestamptz NOT NULL DEFAULT now(),
 error text NOT NULL DEFAULT '', UNIQUE(owner,provider), UNIQUE(owner,id)
);
CREATE TABLE oauth_states (
 state_hash text PRIMARY KEY, session_hash text NOT NULL REFERENCES sessions ON DELETE CASCADE,
 provider text NOT NULL, verifier text NOT NULL, scope_write boolean NOT NULL, expires_at timestamptz NOT NULL
);
CREATE TABLE sources (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 connection uuid NOT NULL, remote_id text NOT NULL, kind text NOT NULL, title text NOT NULL,
 body text NOT NULL, url text NOT NULL, occurred_at timestamptz NOT NULL, metadata jsonb NOT NULL,
 content_hash text NOT NULL, suppressed boolean NOT NULL DEFAULT false,
 search tsvector GENERATED ALWAYS AS (setweight(to_tsvector('english',title),'A') || setweight(to_tsvector('english',body),'B')) STORED,
 UNIQUE(owner,connection,remote_id), UNIQUE(owner,id),
 FOREIGN KEY(owner,connection) REFERENCES connections(owner,id) ON DELETE CASCADE
);
CREATE INDEX sources_search ON sources USING gin(search);
CREATE INDEX sources_recent ON sources(owner,occurred_at DESC,id);
CREATE TABLE memories (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 source uuid, category text NOT NULL CHECK(category IN ('episodic','semantic','operational','preference')),
 statement text NOT NULL, provenance text NOT NULL, confidence real NOT NULL CHECK(confidence BETWEEN 0 AND 1),
 extractor text NOT NULL, content_hash text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(),
 invalidated_at timestamptz, superseded_by uuid, UNIQUE(owner,id),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX memories_current ON memories(owner,source,category) WHERE invalidated_at IS NULL AND source IS NOT NULL;
CREATE INDEX memories_recent ON memories(owner,created_at DESC);
CREATE TABLE embeddings (
 owner uuid NOT NULL, source uuid NOT NULL, model text NOT NULL, content_hash text NOT NULL,
 dimensions int NOT NULL CHECK(dimensions BETWEEN 1 AND 4096), value vector NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(owner,source,model),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE,
 CHECK (vector_dims(value)=dimensions)
);
CREATE TABLE entities (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 kind text NOT NULL, identifier text NOT NULL, name text NOT NULL, UNIQUE(owner,kind,identifier), UNIQUE(owner,id)
);
CREATE TABLE source_entities (
 owner uuid NOT NULL, source uuid NOT NULL, entity uuid NOT NULL, relationship text NOT NULL,
 PRIMARY KEY(owner,source,entity,relationship),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE,
 FOREIGN KEY(owner,entity) REFERENCES entities(owner,id) ON DELETE CASCADE
);
CREATE TABLE tasks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 dedup_key text, title text NOT NULL, description text NOT NULL DEFAULT '',
 kind text NOT NULL DEFAULT 'general', origin text NOT NULL DEFAULT 'manual', project text NOT NULL DEFAULT '',
 status text NOT NULL DEFAULT 'open' CHECK(status IN ('suggested','open','in_progress','waiting','blocked','completed','dismissed')),
 due_at timestamptz, priority int NOT NULL DEFAULT 2 CHECK(priority BETWEEN 1 AND 3), confidence real NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(owner,id), UNIQUE(owner,dedup_key)
);
CREATE INDEX tasks_recent ON tasks(owner,updated_at DESC,id);
CREATE TABLE task_evidence (
 owner uuid NOT NULL, task uuid NOT NULL, source uuid NOT NULL,
 PRIMARY KEY(owner,task,source),
 FOREIGN KEY(owner,task) REFERENCES tasks(owner,id) ON DELETE CASCADE,
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE
);
CREATE TABLE task_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, owner uuid NOT NULL, task uuid NOT NULL,
 status text NOT NULL, reason text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(owner,task) REFERENCES tasks(owner,id) ON DELETE CASCADE
);
CREATE TABLE runs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 task uuid, connection uuid, tool text NOT NULL, payload jsonb NOT NULL, payload_hash text NOT NULL,
 state text NOT NULL CHECK(state IN ('approval','queued','executing','verified','observed','uncertain','failed','rejected','cancelled','expired')),
 execute_until timestamptz NOT NULL DEFAULT now()+interval '30 minutes',
 approved_at timestamptz, started_at timestamptz, provider_ref text NOT NULL DEFAULT '',
 outcome jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(owner,id), FOREIGN KEY(owner,task) REFERENCES tasks(owner,id) ON DELETE CASCADE,
 FOREIGN KEY(owner,connection) REFERENCES connections(owner,id) ON DELETE CASCADE
);
CREATE TABLE run_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, owner uuid NOT NULL, run uuid NOT NULL,
 stage text NOT NULL, data jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(owner,run) REFERENCES runs(owner,id) ON DELETE CASCADE
);
CREATE TABLE audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 event text NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE jobs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 kind text NOT NULL, target uuid NOT NULL, active boolean NOT NULL DEFAULT true,
 available_at timestamptz NOT NULL DEFAULT now(), lease_until timestamptz,
 lease_token uuid, attempts int NOT NULL DEFAULT 0, error text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX jobs_single ON jobs(owner,kind,target) WHERE active;
CREATE INDEX jobs_ready ON jobs(available_at) WHERE active;
CREATE TABLE ai_usage (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 model text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), tokens int NOT NULL DEFAULT 0,
 reserved_cents numeric NOT NULL DEFAULT 0, latency_ms int, failed boolean NOT NULL DEFAULT false
);
CREATE TABLE source_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, owner uuid NOT NULL, source uuid NOT NULL,
 content_hash text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE
);
CREATE TABLE memory_suppressions (
 owner uuid NOT NULL, source uuid NOT NULL, PRIMARY KEY(owner,source),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE
);
