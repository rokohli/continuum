package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	projectExportRecords = 1000
	projectExportBytes   = 1 << 20
	projectExportLimits  = "This is a reference snapshot. Continuum cannot import it to restore a workspace. It omits original source bodies, session and connection data, workflow state, note attachments, and links outside this project. Titles and statements retain their authored text."
)

// Select portable fields explicitly. Raw provider and note metadata can contain credentials or unrelated context.
const projectExportQuery = `WITH project AS (
 SELECT id,kind,name FROM entities WHERE owner=$1 AND id=$2 AND kind IN('project','repository')
 ), source_rows AS MATERIALIZED (
 SELECT s.id,s.kind,s.title,c.provider,s.connection,
 CASE WHEN s.kind NOT IN('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL THEN s.occurred_at END AS occurred_at,
 CASE WHEN s.kind='local_file' THEN s.metadata->>'FilePath' END AS file_path,
 CASE WHEN s.kind='local_file' THEN s.metadata->>'FileSection' END AS file_section,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata#>>'{Handoff,summary}' END AS agent_summary,
 CASE s.kind WHEN 'agent_handoff' THEN 'agent_reported' WHEN 'agent_decision' THEN 'proposed' END AS agent_state,
 CASE WHEN s.kind='local_file' AND jsonb_typeof(s.metadata#>'{FileNote,links}')='array'
 THEN s.metadata#>'{FileNote,links}' ELSE '[]'::jsonb END AS note_targets
 FROM project p JOIN sources s ON s.owner=$1 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE NOT s.suppressed AND EXISTS (SELECT 1 FROM source_entities x
 WHERE (x.owner,x.source,x.entity)=(s.owner,s.id,p.id) AND x.relationship<>'excluded'
 AND (x.relationship='confirmed' OR NOT EXISTS (SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity) AND excluded.relationship='excluded')))
 ORDER BY s.id LIMIT ($3::int+1)
 ), memory_rows AS MATERIALIZED (
 SELECT m.id,m.source,m.category,m.statement,m.provenance,m.confidence,m.extractor,m.created_at,
 m.fact_type,m.fact_topic,m.fact_at,m.decision_state,m.superseded_by
 FROM source_rows s JOIN memories m ON m.owner=$1 AND m.source=s.id
 WHERE m.invalidated_at IS NULL AND NOT EXISTS (SELECT 1 FROM memory_suppressions x
 WHERE (x.owner,x.source,x.fact_key)=(m.owner,m.source,m.fact_key))
 ORDER BY m.id LIMIT ($3::int+1)
 ), relationships AS MATERIALIZED (
 SELECT x.source,x.entity,x.relationship FROM source_rows s JOIN source_entities x ON x.owner=$1 AND x.source=s.id
 WHERE x.relationship<>'excluded' AND (x.relationship='confirmed' OR NOT EXISTS (SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity) AND excluded.relationship='excluded'))
 ORDER BY x.source,x.entity,x.relationship LIMIT ($3::int+1)
 ), related_entities AS MATERIALIZED (
 SELECT e.id,e.kind,e.name FROM entities e WHERE e.owner=$1
 AND (e.id=$2 OR EXISTS (SELECT 1 FROM relationships x WHERE x.entity=e.id))
 ORDER BY e.id LIMIT ($3::int+1)
 ), note_links AS MATERIALIZED (
 SELECT DISTINCT s.id AS source, target.id AS related_source FROM source_rows s
 CROSS JOIN LATERAL jsonb_array_elements_text(s.note_targets) t(path)
 JOIN source_rows target ON target.file_section='1' AND target.connection=s.connection AND target.id<>s.id
 AND target.file_path=CASE WHEN strpos(t.path,'/')>0 THEN t.path ELSE regexp_replace(s.file_path,'[^/]+$','')||t.path END
 ORDER BY 1,2 LIMIT ($3::int+1)
 ), document AS MATERIALIZED (
 SELECT CASE WHEN (SELECT count(*) FROM source_rows)+(SELECT count(*) FROM memory_rows)+
 (SELECT count(*) FROM relationships)+(SELECT count(*) FROM related_entities)+(SELECT count(*) FROM note_links) <= $3
 THEN jsonb_build_object('version',1,'restoration_limits',$5::text,'project',to_jsonb(p),
 'sources',coalesce((SELECT jsonb_agg(to_jsonb(s) ORDER BY s.id) FROM (
 SELECT id,kind,title,provider,occurred_at,file_path,file_section,agent_summary,agent_state FROM source_rows)s),'[]'),
 'memories',coalesce((SELECT jsonb_agg((to_jsonb(m)-'superseded_by') || jsonb_build_object('resolution',d.resolution,'replacement',replacement.id) ORDER BY m.id)
 FROM memory_rows m LEFT JOIN memory_decisions d ON d.owner=$1 AND d.id=m.id
 LEFT JOIN memory_rows replacement ON replacement.id=coalesce(d.replacement,m.superseded_by)),'[]'),
 'entities',coalesce((SELECT jsonb_agg(to_jsonb(e) ORDER BY e.id) FROM related_entities e),'[]'),
 'relationships',coalesce((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.source,x.entity,x.relationship) FROM relationships x),'[]'),
 'note_links',coalesce((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.source,x.related_source) FROM note_links x),'[]'))::text END AS body
 FROM project p
 ) SELECT CASE WHEN octet_length(body)<=$4 THEN body END FROM document`

func (a *app) projectExport(w http.ResponseWriter, r *http.Request) {
	id := sqlID(r)
	if !uuidRE.MatchString(id) {
		fail(w, 404, "Project not found")
		return
	}
	format := r.URL.Query().Get("format")
	if format != "" && format != "json" && format != "markdown" {
		fail(w, 400, "Choose json or markdown for the export format")
		return
	}
	var data *string
	err := a.db.QueryRow(r.Context(), projectExportQuery, uid(r), id, projectExportRecords, projectExportBytes, projectExportLimits).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Project not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if data == nil {
		fail(w, 413, "Project export exceeds 1,000 records or 1 MiB")
		return
	}
	body, contentType, extension := *data, "application/json", ".json"
	if format == "markdown" {
		body, err = projectExportMarkdown(body)
		if err != nil {
			internal(w, err)
			return
		}
		contentType, extension = "text/markdown; charset=utf-8", ".md"
	}
	if len(body) > projectExportBytes {
		fail(w, 413, "Project export exceeds 1 MiB in this format")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="continuum-project-`+id+extension+`"`)
	_, _ = w.Write([]byte(body))
}

func projectExportMarkdown(body string) (string, error) {
	var snapshot struct {
		Project  struct{ Name string }
		Memories []struct{ Statement string }
	}
	if err := json.Unmarshal([]byte(body), &snapshot); err != nil {
		return "", err
	}
	text := strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "`", "\\`", "*", "\\*", "_", "\\_", "<", "&lt;", ">", "&gt;", "&", "&amp;")
	inline := func(value string) string { return text.Replace(strings.Join(strings.Fields(value), " ")) }
	var doc bytes.Buffer
	fmt.Fprintf(&doc, "# %s\n\n%s\n\n## Memories\n\n", inline(snapshot.Project.Name), projectExportLimits)
	for _, m := range snapshot.Memories {
		fmt.Fprintf(&doc, "- %s\n", inline(m.Statement))
	}
	fmt.Fprint(&doc, "\n## Structured data and evidence relationships\n\n```json\n")
	if err := json.Indent(&doc, []byte(body), "", "  "); err != nil {
		return "", err
	}
	doc.WriteString("\n```\n")
	return doc.String(), nil
}
