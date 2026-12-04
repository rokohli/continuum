ALTER TABLE memories ADD COLUMN owner_superseded_by uuid;
ALTER TABLE memories ADD CONSTRAINT memories_owner_supersession
 FOREIGN KEY (owner,owner_superseded_by) REFERENCES memories(owner,id) ON DELETE SET NULL (owner_superseded_by);
CREATE INDEX memories_owner_supersession_idx ON memories(owner,owner_superseded_by) WHERE owner_superseded_by IS NOT NULL;

CREATE OR REPLACE VIEW memory_decisions AS
 WITH active_decisions AS NOT MATERIALIZED (
  SELECT m.*, kept.id AS explicitly_superseded_by
  FROM memories m
  JOIN sources s ON (s.owner,s.id)=(m.owner,m.source) AND NOT s.suppressed
  LEFT JOIN memories kept ON (kept.owner,kept.id)=(m.owner,m.owner_superseded_by)
  AND kept.invalidated_at IS NULL AND kept.owner_superseded_by IS NULL
  AND kept.fact_type='decision' AND kept.decision_state IN('approved','replacement')
  AND (kept.fact_project,kept.fact_topic)=(m.fact_project,m.fact_topic)
  AND EXISTS(SELECT 1 FROM sources evidence WHERE (evidence.owner,evidence.id)=(kept.owner,kept.source) AND NOT evidence.suppressed)
  WHERE m.fact_type='decision' AND m.invalidated_at IS NULL
 )
 SELECT m.owner,m.id, CASE
 WHEN m.decision_state='proposal' THEN 'proposal'
 WHEN m.explicitly_superseded_by IS NOT NULL OR next.id IS NOT NULL THEN 'superseded'
 WHEN competing.id IS NOT NULL AND (m.decision_state<>'replacement' OR m.fact_at IS NULL) THEN 'needs_review'
 ELSE 'current' END AS resolution, coalesce(m.explicitly_superseded_by,next.id) AS replacement,
 EXISTS(SELECT 1 FROM active_decisions rejected WHERE (rejected.owner,rejected.explicitly_superseded_by)=(m.owner,m.id)) AS owner_confirmed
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
