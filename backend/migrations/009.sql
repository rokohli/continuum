ALTER TABLE memories ADD COLUMN fact_at timestamptz;

UPDATE memories m SET fact_at=s.occurred_at FROM sources s
 WHERE (m.owner,m.source)=(s.owner,s.id) AND m.fact_key<>''
 AND s.kind='ai_conversation' AND s.metadata->>'Created' IS NOT NULL;

CREATE OR REPLACE VIEW memory_decisions AS
 SELECT m.owner,m.id, CASE
 WHEN m.decision_state='proposal' THEN 'proposal'
 WHEN next.id IS NOT NULL THEN 'superseded'
 WHEN competing.id IS NOT NULL AND (m.decision_state<>'replacement' OR m.fact_at IS NULL) THEN 'needs_review'
 ELSE 'current' END AS resolution, next.id AS replacement
 FROM memories m
 LEFT JOIN LATERAL (
  SELECT newer.id FROM memories newer
  WHERE newer.owner=m.owner AND newer.fact_project=m.fact_project AND newer.fact_topic=m.fact_topic
  AND newer.fact_key<>m.fact_key AND newer.decision_state='replacement' AND newer.invalidated_at IS NULL
  AND newer.fact_at>m.fact_at
  ORDER BY newer.fact_at DESC,newer.id LIMIT 1
 ) next ON m.fact_project<>'' AND m.fact_topic<>'' AND m.decision_state IN('approved','replacement')
 LEFT JOIN LATERAL (
  SELECT other.id FROM memories other WHERE other.owner=m.owner AND other.fact_project=m.fact_project
  AND other.fact_topic=m.fact_topic AND other.fact_key<>m.fact_key AND other.id<>m.id
  AND other.decision_state IN('approved','replacement') AND other.invalidated_at IS NULL LIMIT 1
 ) competing ON m.fact_project<>'' AND m.fact_topic<>''
 WHERE m.fact_type='decision' AND m.invalidated_at IS NULL;
