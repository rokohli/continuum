-- P2-04: Indexes derived from owner-scale EXPLAIN (ANALYZE, BUFFERS) measurements.

CREATE INDEX IF NOT EXISTS memories_owner_source_idx
 ON memories(owner, source) WHERE source IS NOT NULL;

CREATE INDEX IF NOT EXISTS memories_decision_active_idx
 ON memories(owner, fact_project, fact_topic, decision_state, fact_at DESC, id)
 WHERE fact_type = 'decision' AND invalidated_at IS NULL;

CREATE INDEX IF NOT EXISTS memories_user_correction_search_idx
 ON memories USING gin(to_tsvector('english', statement))
 WHERE invalidated_at IS NULL AND provenance = 'user';

CREATE INDEX IF NOT EXISTS source_entities_owner_entity_idx
 ON source_entities(owner, entity, source, relationship);

CREATE INDEX IF NOT EXISTS source_entities_excluded_idx
 ON source_entities(owner, source, entity) WHERE relationship = 'excluded';

CREATE INDEX IF NOT EXISTS sources_alias_candidates_idx
 ON sources(owner, id)
 WHERE NOT suppressed AND body ~* '(^|\n)[[:blank:]]*(alias|formerly):';

CREATE INDEX IF NOT EXISTS sources_embeddable_idx
 ON sources(owner, connection, id, content_hash)
 WHERE NOT suppressed AND btrim(title || ' ' || body, E' \t\r\n\f\v') <> '';

CREATE INDEX IF NOT EXISTS embeddings_owner_model_dims_idx
 ON embeddings(owner, model, dimensions, source, content_hash);

CREATE INDEX IF NOT EXISTS tasks_owner_project_idx
 ON tasks(owner, lower(project)) WHERE project <> '';

-- Avoid cross-product planning on kept decisions inside memory_decisions when owner_superseded_by IS NULL.
CREATE OR REPLACE VIEW memory_decisions AS
 WITH active_decisions AS NOT MATERIALIZED (
  SELECT m.*,
   CASE WHEN m.owner_superseded_by IS NULL THEN NULL ELSE (
    SELECT kept.id FROM memories kept
    WHERE (kept.owner,kept.id)=(m.owner,m.owner_superseded_by)
     AND kept.invalidated_at IS NULL AND kept.owner_superseded_by IS NULL
     AND kept.fact_type='decision' AND kept.decision_state IN('approved','replacement')
     AND (kept.fact_project,kept.fact_topic)=(m.fact_project,m.fact_topic)
     AND EXISTS(SELECT 1 FROM sources evidence WHERE (evidence.owner,evidence.id)=(kept.owner,kept.source) AND NOT evidence.suppressed)
   ) END AS explicitly_superseded_by
  FROM memories m
  JOIN sources s ON (s.owner,s.id)=(m.owner,m.source) AND NOT s.suppressed
  WHERE m.fact_type='decision' AND m.invalidated_at IS NULL
 )
 SELECT m.owner,m.id, CASE
 WHEN m.decision_state='proposal' THEN 'proposal'
 WHEN m.explicitly_superseded_by IS NOT NULL OR next.id IS NOT NULL THEN 'superseded'
 WHEN competing.id IS NOT NULL AND (m.decision_state<>'replacement' OR m.fact_at IS NULL) THEN 'needs_review'
 ELSE 'current' END AS resolution, coalesce(m.explicitly_superseded_by,next.id) AS replacement,
 (m.explicitly_superseded_by IS NULL AND m.decision_state IN('approved','replacement')
  AND EXISTS(SELECT 1 FROM memories rejected JOIN sources rs ON (rs.owner,rs.id)=(rejected.owner,rejected.source)
   WHERE rejected.owner=m.owner AND rejected.owner_superseded_by=m.id AND rejected.invalidated_at IS NULL
    AND rejected.fact_type='decision' AND (rejected.fact_project,rejected.fact_topic)=(m.fact_project,m.fact_topic) AND NOT rs.suppressed)) AS owner_confirmed
 FROM active_decisions m
 LEFT JOIN LATERAL (
  SELECT newer.id FROM active_decisions newer
  WHERE newer.owner=m.owner AND newer.fact_project=m.fact_project AND newer.fact_topic=m.fact_topic
  AND newer.fact_key<>m.fact_key AND newer.decision_state='replacement' AND newer.explicitly_superseded_by IS NULL
  AND newer.fact_at>m.fact_at
  ORDER BY newer.fact_at DESC,newer.id LIMIT 1
 ) next ON m.fact_project<>'' AND m.fact_topic<>'' AND m.decision_state IN('approved','replacement')
 LEFT JOIN LATERAL (
  SELECT other.id FROM active_decisions other WHERE other.owner=m.owner AND other.fact_project=m.fact_project
  AND other.fact_topic=m.fact_topic AND other.fact_key<>m.fact_key AND other.id<>m.id
  AND other.decision_state IN('approved','replacement') AND other.explicitly_superseded_by IS NULL LIMIT 1
 ) competing ON m.fact_project<>'' AND m.fact_topic<>'';

-- Track per-owner retrieval/embedding revision across API, worker, and direct SQL writes for cache invalidation.
ALTER TABLE users ADD COLUMN IF NOT EXISTS retrieval_revision bigint NOT NULL DEFAULT 0;

CREATE OR REPLACE FUNCTION bump_retrieval_revision_ins() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE users SET retrieval_revision = retrieval_revision + 1
 WHERE id IN (SELECT DISTINCT owner FROM new_rows);
 RETURN NULL;
END;
$$;

CREATE OR REPLACE FUNCTION bump_retrieval_revision_del() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE users SET retrieval_revision = retrieval_revision + 1
 WHERE id IN (SELECT DISTINCT owner FROM old_rows);
 RETURN NULL;
END;
$$;

CREATE OR REPLACE FUNCTION bump_retrieval_revision_conn_upd() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE users SET retrieval_revision = retrieval_revision + 1 WHERE id = NEW.owner;
 IF OLD.owner IS DISTINCT FROM NEW.owner THEN
  UPDATE users SET retrieval_revision = retrieval_revision + 1 WHERE id = OLD.owner;
 END IF;
 RETURN NULL;
END;
$$;

CREATE OR REPLACE FUNCTION bump_retrieval_revision_job() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
  IF NEW.kind = 'embed' THEN
   UPDATE users SET retrieval_revision = retrieval_revision + 1 WHERE id = NEW.owner;
  END IF;
 ELSIF TG_OP = 'DELETE' THEN
  IF OLD.kind = 'embed' THEN
   UPDATE users SET retrieval_revision = retrieval_revision + 1 WHERE id = OLD.owner;
  END IF;
 ELSIF (OLD.kind = 'embed' OR NEW.kind = 'embed')
   AND (OLD.active IS DISTINCT FROM NEW.active OR OLD.kind IS DISTINCT FROM NEW.kind OR OLD.generation IS DISTINCT FROM NEW.generation) THEN
  UPDATE users SET retrieval_revision = retrieval_revision + 1 WHERE id = NEW.owner;
 END IF;
 RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS sources_rev_ins ON sources;
CREATE TRIGGER sources_rev_ins AFTER INSERT ON sources REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_ins();
DROP TRIGGER IF EXISTS sources_rev_upd ON sources;
CREATE TRIGGER sources_rev_upd AFTER UPDATE ON sources REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_ins();
DROP TRIGGER IF EXISTS sources_rev_del ON sources;
CREATE TRIGGER sources_rev_del AFTER DELETE ON sources REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_del();

DROP TRIGGER IF EXISTS embeddings_rev_ins ON embeddings;
CREATE TRIGGER embeddings_rev_ins AFTER INSERT ON embeddings REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_ins();
DROP TRIGGER IF EXISTS embeddings_rev_upd ON embeddings;
CREATE TRIGGER embeddings_rev_upd AFTER UPDATE ON embeddings REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_ins();
DROP TRIGGER IF EXISTS embeddings_rev_del ON embeddings;
CREATE TRIGGER embeddings_rev_del AFTER DELETE ON embeddings REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_del();

DROP TRIGGER IF EXISTS connections_rev_ins ON connections;
CREATE TRIGGER connections_rev_ins AFTER INSERT ON connections REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_ins();
DROP TRIGGER IF EXISTS connections_rev_upd ON connections;
CREATE TRIGGER connections_rev_upd AFTER UPDATE ON connections FOR EACH ROW
WHEN (
 OLD.owner IS DISTINCT FROM NEW.owner
 OR OLD.provider IS DISTINCT FROM NEW.provider
 OR OLD.status IS DISTINCT FROM NEW.status
 OR coalesce(OLD.config->'hostSync', 'false'::jsonb) IS DISTINCT FROM coalesce(NEW.config->'hostSync', 'false'::jsonb)
)
EXECUTE FUNCTION bump_retrieval_revision_conn_upd();
DROP TRIGGER IF EXISTS connections_rev_del ON connections;
CREATE TRIGGER connections_rev_del AFTER DELETE ON connections REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_del();

DROP TRIGGER IF EXISTS suppressions_rev_ins ON memory_suppressions;
CREATE TRIGGER suppressions_rev_ins AFTER INSERT ON memory_suppressions REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_ins();
DROP TRIGGER IF EXISTS suppressions_rev_upd ON memory_suppressions;
CREATE TRIGGER suppressions_rev_upd AFTER UPDATE ON memory_suppressions REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_ins();
DROP TRIGGER IF EXISTS suppressions_rev_del ON memory_suppressions;
CREATE TRIGGER suppressions_rev_del AFTER DELETE ON memory_suppressions REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION bump_retrieval_revision_del();

DROP TRIGGER IF EXISTS jobs_rev_trg ON jobs;
CREATE TRIGGER jobs_rev_trg AFTER INSERT OR UPDATE OR DELETE ON jobs FOR EACH ROW EXECUTE FUNCTION bump_retrieval_revision_job();
