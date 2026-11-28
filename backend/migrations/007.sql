ALTER TABLE connections DROP CONSTRAINT connections_provider_check;
ALTER TABLE connections ADD CONSTRAINT connections_provider_check
 CHECK(provider IN ('demo','gmail','github','calendar','chatgpt','claude'));

ALTER TABLE tasks DROP CONSTRAINT tasks_status_check;
ALTER TABLE tasks ADD CONSTRAINT tasks_status_check
 CHECK(status IN ('historical_candidate','suggested','open','in_progress','waiting','blocked','completed','dismissed'));

ALTER TABLE memories ADD COLUMN fact_key text NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN fact_type text NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN fact_topic text NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN fact_project text NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN decision_state text NOT NULL DEFAULT '';
DROP INDEX memories_current;
CREATE UNIQUE INDEX memories_current ON memories(owner,source,category,fact_key)
 WHERE invalidated_at IS NULL AND source IS NOT NULL;
CREATE INDEX memories_fact_key ON memories(owner,fact_key) WHERE fact_key<>'';
CREATE INDEX memories_fact_topic ON memories(owner,fact_project,fact_topic) WHERE fact_topic<>'';

CREATE TABLE imports (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 provider text NOT NULL CHECK(provider IN ('chatgpt','claude')), filename text NOT NULL,
 status text NOT NULL DEFAULT 'preview' CHECK(status IN ('preview','queued','running','pending','paused','completed','cancelled','failed')),
 created_at timestamptz NOT NULL DEFAULT now(), started_at timestamptz, completed_at timestamptz,
 raw bytea, raw_expires timestamptz, skipped_files integer NOT NULL DEFAULT 0,
 extract boolean NOT NULL DEFAULT true, inference text NOT NULL DEFAULT 'off',
 model text NOT NULL DEFAULT '', embedding_model text NOT NULL DEFAULT '',
 token_budget bigint NOT NULL DEFAULT 0, cost_budget integer NOT NULL DEFAULT 0,
 input_tokens bigint NOT NULL DEFAULT 0, output_tokens bigint NOT NULL DEFAULT 0,
 reserved_cents integer NOT NULL DEFAULT 0, embedding_operations bigint NOT NULL DEFAULT 0,
 failed_attempts integer NOT NULL DEFAULT 0, error text NOT NULL DEFAULT '',
 messages_processed integer NOT NULL DEFAULT 0, duplicates integer NOT NULL DEFAULT 0,
 UNIQUE(owner,id)
);
CREATE INDEX imports_owner ON imports(owner,created_at DESC);
CREATE TABLE import_conversations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL, batch uuid NOT NULL,
 provider_id text NOT NULL, title text NOT NULL, category text NOT NULL,
 created_at timestamptz, updated_at timestamptz, current_node text NOT NULL,
 metadata jsonb NOT NULL, messages integer NOT NULL, reference_messages integer NOT NULL,
 selected boolean NOT NULL DEFAULT false,
 UNIQUE(owner,id), UNIQUE(owner,batch,id),
 FOREIGN KEY(owner,batch) REFERENCES imports(owner,id) ON DELETE CASCADE
);
CREATE INDEX import_conversations_batch ON import_conversations(owner,batch,id);
CREATE TABLE import_pages (
 owner uuid NOT NULL, batch uuid NOT NULL, conversation uuid NOT NULL, ordinal integer NOT NULL, payload bytea NOT NULL,
 PRIMARY KEY(owner,batch,conversation,ordinal),
 FOREIGN KEY(owner,batch,conversation) REFERENCES import_conversations(owner,batch,id) ON DELETE CASCADE
);
CREATE TABLE import_evidence (
 owner uuid NOT NULL, batch uuid NOT NULL, conversation uuid NOT NULL, source uuid NOT NULL,
 ordinal integer NOT NULL, part integer NOT NULL, enriched boolean NOT NULL DEFAULT false, failure text NOT NULL DEFAULT '',
 PRIMARY KEY(owner,conversation,source),
 FOREIGN KEY(owner,batch,conversation) REFERENCES import_conversations(owner,batch,id) ON DELETE CASCADE,
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE
);
CREATE INDEX import_evidence_source ON import_evidence(owner,source);
CREATE INDEX import_evidence_batch ON import_evidence(owner,batch,source);
CREATE INDEX import_evidence_work ON import_evidence(owner,batch,source) WHERE NOT enriched;

CREATE TABLE import_analysis (
 owner uuid NOT NULL, source uuid NOT NULL, model text NOT NULL,
 PRIMARY KEY(owner,source,model),
 FOREIGN KEY(owner,source) REFERENCES sources(owner,id) ON DELETE CASCADE
);

ALTER TABLE memory_suppressions DROP CONSTRAINT memory_suppressions_pkey;
ALTER TABLE memory_suppressions ADD COLUMN fact_key text NOT NULL DEFAULT '';
ALTER TABLE memory_suppressions ADD PRIMARY KEY(owner,source,fact_key);
CREATE INDEX embeddings_content ON embeddings(owner,model,content_hash);
CREATE INDEX sources_import_node ON sources(owner,connection,(metadata->>'Node')) WHERE kind IN('ai_conversation','ai_summary');
CREATE INDEX import_evidence_order ON import_evidence(owner,conversation,ordinal,part);

CREATE VIEW memory_decisions AS
 SELECT m.owner,m.id, CASE
 WHEN m.decision_state='proposal' THEN 'proposal'
 WHEN next.id IS NOT NULL THEN 'superseded'
 WHEN competing.id IS NOT NULL AND m.decision_state<>'replacement' THEN 'needs_review'
 ELSE 'current' END AS resolution, next.id AS replacement
 FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 LEFT JOIN LATERAL (
  SELECT newer.id FROM memories newer JOIN sources n ON (n.owner,n.id)=(newer.owner,newer.source)
  WHERE newer.owner=m.owner AND newer.fact_project=m.fact_project AND newer.fact_topic=m.fact_topic
  AND newer.fact_key<>m.fact_key AND newer.decision_state='replacement' AND newer.invalidated_at IS NULL
  AND n.metadata->>'Created' IS NOT NULL AND n.occurred_at>s.occurred_at
  ORDER BY n.occurred_at DESC,n.id LIMIT 1
 ) next ON m.fact_project<>'' AND m.fact_topic<>'' AND s.metadata->>'Created' IS NOT NULL AND m.decision_state IN('approved','replacement')
 LEFT JOIN LATERAL (
  SELECT other.id FROM memories other WHERE other.owner=m.owner AND other.fact_project=m.fact_project
  AND other.fact_topic=m.fact_topic AND other.fact_key<>m.fact_key AND other.id<>m.id
  AND other.decision_state IN('approved','replacement') AND other.invalidated_at IS NULL LIMIT 1
 ) competing ON m.fact_project<>'' AND m.fact_topic<>''
 WHERE m.fact_type='decision' AND m.invalidated_at IS NULL;

CREATE INDEX memories_exact_observation ON memories(owner,(md5(regexp_replace(lower(btrim(statement)),'[[:space:][:punct:]]+',' ','g'))))
 WHERE invalidated_at IS NULL;
