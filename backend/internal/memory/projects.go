package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

const (
	ProjectExportRecords = 1000
	ProjectExportBytes   = 1 << 20
	ProjectExportLimits  = "This is a portable reference snapshot (version 1). Continuum can preview and additively restore its structured project metadata, source stubs, memories, entities, relationships, and note links via POST /api/projects/restore. It omits original source bodies, credentials, session and connection data, workflow state, approvals, execution history, note attachments, and links outside this project. Titles and statements retain their authored text."
)

// ProjectExportQuery selects portable project fields without raw provider credentials.
const ProjectExportQuery = `WITH project AS (
 SELECT id,kind,name FROM entities WHERE owner=$1 AND id=$2 AND kind IN('project','repository')
 ), source_rows AS MATERIALIZED (
 SELECT s.id,s.kind,s.title,coalesce(nullif(s.metadata->>'RestoredProvider',''),c.provider) AS provider,s.connection,
 CASE WHEN s.kind NOT IN('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL THEN s.occurred_at END AS occurred_at,
 CASE WHEN s.kind='local_file' THEN s.metadata->>'FilePath' END AS file_path,
 CASE WHEN s.kind='local_file' THEN s.metadata->>'FileSection' END AS file_section,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata#>>'{Handoff,summary}' END AS agent_summary,
 CASE s.kind WHEN 'agent_handoff' THEN 'agent_reported' WHEN 'agent_decision' THEN 'proposed' END AS agent_state,
 CASE WHEN s.kind='local_file' AND jsonb_typeof(s.metadata#>'{FileNote,links}')='array'
 THEN s.metadata#>'{FileNote,links}' ELSE '[]'::jsonb END AS note_targets,
 CASE WHEN jsonb_typeof(s.metadata->'RestoredNoteLinks')='array'
 THEN s.metadata->'RestoredNoteLinks' END AS restored_note_targets
 FROM project p JOIN sources s ON s.owner=$1 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE NOT s.suppressed AND EXISTS (SELECT 1 FROM source_entities x
 WHERE (x.owner,x.source,x.entity)=(s.owner,s.id,p.id) AND ` + core.ActiveRelationship + `)
 ORDER BY s.id LIMIT ($3::int+1)
 ), memory_rows AS MATERIALIZED (
 SELECT m.id,m.source,m.category,m.statement,m.provenance,m.confidence,m.extractor,m.created_at,
 m.fact_key,m.fact_type,m.fact_topic,m.fact_project,m.fact_at,m.decision_state,m.superseded_by,m.owner_superseded_by
 FROM source_rows s JOIN memories m ON m.owner=$1 AND m.source=s.id
 WHERE m.invalidated_at IS NULL AND NOT EXISTS (SELECT 1 FROM memory_suppressions x
 WHERE (x.owner,x.source,x.fact_key)=(m.owner,m.source,m.fact_key))
 ORDER BY m.id LIMIT ($3::int+1)
 ), relationships AS MATERIALIZED (
 SELECT x.source,x.entity,x.relationship FROM source_rows s JOIN source_entities x ON x.owner=$1 AND x.source=s.id
 WHERE ` + core.ActiveRelationship + `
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
 WHERE s.restored_note_targets IS NULL
 UNION
 SELECT DISTINCT s.id AS source, target.id AS related_source FROM source_rows s
 CROSS JOIN LATERAL jsonb_array_elements_text(s.restored_note_targets) t(id)
 JOIN source_rows target ON target.id::text=t.id AND target.id<>s.id
 ORDER BY 1,2 LIMIT ($3::int+1)
 ), document AS MATERIALIZED (
 SELECT CASE WHEN (SELECT count(*) FROM source_rows)+(SELECT count(*) FROM memory_rows)+
 (SELECT count(*) FROM relationships)+(SELECT count(*) FROM related_entities)+(SELECT count(*) FROM note_links) <= $3
 THEN jsonb_build_object('version',1,'restoration_limits',$5::text,'project',to_jsonb(p),
 'sources',coalesce((SELECT jsonb_agg(to_jsonb(s) ORDER BY s.id) FROM (
 SELECT id,kind,title,provider,occurred_at,file_path,file_section,agent_summary,agent_state FROM source_rows)s),'[]'),
 'memories',coalesce((SELECT jsonb_agg((to_jsonb(m)-'superseded_by'-'owner_superseded_by') || jsonb_build_object('resolution',d.resolution,'replacement',replacement.id,'owner_superseded',(m.owner_superseded_by IS NOT NULL AND replacement.id IS NOT NULL AND m.owner_superseded_by=replacement.id)) ORDER BY m.id)
 FROM memory_rows m LEFT JOIN memory_decisions d ON d.owner=$1 AND d.id=m.id
 LEFT JOIN memory_rows replacement ON replacement.id=coalesce(d.replacement,m.superseded_by)),'[]'),
 'entities',coalesce((SELECT jsonb_agg(to_jsonb(e) ORDER BY e.id) FROM related_entities e),'[]'),
 'relationships',coalesce((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.source,x.entity,x.relationship) FROM relationships x),'[]'),
 'note_links',coalesce((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.source,x.related_source) FROM note_links x),'[]'))::text END AS body
 FROM project p
 ) SELECT CASE WHEN octet_length(body)<=$4 THEN body END FROM document`

func (s *Service) ProjectExport(w http.ResponseWriter, r *http.Request, owner, id string) {
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Project not found")
		return
	}
	format := r.URL.Query().Get("format")
	if format != "" && format != "json" && format != "markdown" {
		core.Fail(w, 400, "Choose json or markdown for the export format")
		return
	}
	var data *string
	err := s.deps.DB.QueryRow(r.Context(), ProjectExportQuery, owner, id, ProjectExportRecords, ProjectExportBytes, ProjectExportLimits).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 404, "Project not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	if data == nil {
		core.Fail(w, 413, "Project export exceeds 1,000 records or 1 MiB")
		return
	}
	body, contentType, extension := *data, "application/json", ".json"
	if format == "markdown" {
		body, err = ProjectExportMarkdown(body)
		if err != nil {
			core.Internal(w, err)
			return
		}
		contentType, extension = "text/markdown; charset=utf-8", ".md"
	}
	if len(body) > ProjectExportBytes {
		core.Fail(w, 413, "Project export exceeds 1 MiB in this format")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="continuum-project-`+id+extension+`"`)
	_, _ = w.Write([]byte(body))
}

func ProjectExportMarkdown(body string) (string, error) {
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
	fmt.Fprintf(&doc, "# %s\n\n%s\n\n## Memories\n\n", inline(snapshot.Project.Name), ProjectExportLimits)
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

const RelatedSourcesSQL = `SELECT DISTINCT s.* FROM source_entities x JOIN sources s ON (x.owner,x.source)=(s.owner,s.id)
 WHERE x.owner=$1 AND x.entity=$2 AND NOT s.suppressed AND ` + core.ActiveRelationship

const RelatedEntityRowsSQL = `SELECT DISTINCT ON (e.id) e.id,e.name,e.kind,x.relationship,s.id AS source,s.title AS source_title,
 CASE WHEN s.kind NOT IN('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL THEN s.occurred_at END AS occurred_at
 FROM linked s JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id)
 JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity)
 CROSS JOIN filters f
 WHERE e.id<>p.id AND e.kind IN('person','project','repository') AND ` + core.ActiveRelationship + `
 AND (f.kind='' OR e.kind=f.kind) AND (f.relationship='' OR x.relationship=f.relationship)
 AND (f.name='' OR strpos(lower(e.name),lower(f.name))>0)
 ORDER BY e.id,s.occurred_at DESC,s.id,x.relationship`

func (s *Service) ImportProjects(w http.ResponseWriter, r *http.Request, owner string) {
	core.QueryJSON(r.Context(), s.deps.DB, w, `SELECT coalesce(jsonb_agg(to_jsonb(p)),'[]') FROM (
 SELECT e.id,e.name,e.kind,count(DISTINCT s.id) evidence_count,
 min(s.occurred_at) FILTER(WHERE s.kind NOT IN ('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL) first_discussed
 FROM entities e JOIN source_entities x ON (x.owner,x.entity)=(e.owner,e.id)
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE e.owner=$1 AND e.kind IN ('repository','project') AND NOT s.suppressed AND `+core.ActiveRelationship+`
 GROUP BY e.id ORDER BY e.name,e.id LIMIT 100 OFFSET $2)p`, owner, core.QueryOffset(r))
}

func RelatedEntityFilters(w http.ResponseWriter, r *http.Request) (kind, relationship, name string, ok bool) {
	params := r.URL.Query()
	kind, relationship = params.Get("entity_kind"), params.Get("relationship")
	name = strings.TrimSpace(params.Get("entity_query"))
	if len(name) > 240 || strings.ContainsRune(name, 0) {
		core.Fail(w, 400, "Provide a shorter related entity search")
		return "", "", "", false
	}
	switch kind {
	case "", "person", "project", "repository":
	default:
		core.Fail(w, 400, "Choose a related entity type")
		return "", "", "", false
	}
	switch relationship {
	case "", "confirmed", "references", "import", "agent_reported":
	default:
		core.Fail(w, 400, "Choose a source link type")
		return "", "", "", false
	}
	return kind, relationship, name, true
}

func (s *Service) EntityRelated(w http.ResponseWriter, r *http.Request, owner, id string) {
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Entity not found")
		return
	}
	kind, relationship, name, ok := RelatedEntityFilters(w, r)
	if !ok {
		return
	}
	core.QueryJSON(r.Context(), s.deps.DB, w, `WITH linked AS (`+RelatedSourcesSQL+`),
 filters AS (SELECT $3::text kind,$4::text relationship,$5::text name)
 SELECT jsonb_build_object('id',p.id,'name',p.name,'kind',p.kind,'related',page.items-12,
 'has_more',jsonb_array_length(page.items)>12)
 FROM entities p CROSS JOIN LATERAL (
 SELECT coalesce(jsonb_agg(to_jsonb(item)||to_jsonb(evidence) ORDER BY item.kind,item.name,item.id),'[]') items
 FROM (SELECT * FROM (`+RelatedEntityRowsSQL+`) rows ORDER BY kind,name,id LIMIT 13 OFFSET $6)item
 CROSS JOIN LATERAL (
  SELECT (array_agg(m.confidence ORDER BY m.created_at DESC,m.id))[1] AS evidence_confidence,
   coalesce(bool_or(d.resolution='needs_review'),false) AS evidence_conflict
  FROM memories m LEFT JOIN memory_decisions d USING(owner,id)
  WHERE m.owner=$1 AND m.source=item.source AND m.invalidated_at IS NULL
 ) evidence
 )page WHERE p.owner=$1 AND p.id=$2 AND p.kind IN('person','project','repository')`,
		owner, id, kind, relationship, name, core.QueryOffset(r))
}

const TimelineFields = ` SELECT s.id AS source,s.title,s.body,s.url,s.kind,CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN c.provider END AS agent,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata->'Handoff' END AS handoff,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata->>'Session' END AS agent_session,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata->>'State' END AS agent_state,
 coalesce(m.fact_at,CASE
 WHEN s.kind IN ('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL OR s.kind='local_file' AND m.id IS NOT NULL THEN NULL
 ELSE s.occurred_at END) AS occurred_at,
 m.id AS memory,m.statement,m.fact_type,m.decision_state,m.provenance,d.resolution,d.replacement,d.owner_confirmed,m.invalidated_at
`
const TimelineJoins = ` LEFT JOIN memories m ON (m.owner,m.source)=(s.owner,s.id) AND (m.invalidated_at IS NULL OR m.fact_type='decision')
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)`
const timelineResponseFields = `source,title,left(body,1600) body,url,kind,agent,handoff,agent_session,agent_state,occurred_at,memory,statement,fact_type,decision_state,resolution,replacement,owner_confirmed`
const pendingAgentContribution = `(kind,agent_state) IN(('agent_handoff','agent_reported'),('agent_decision','proposed'))`
const recordedProjectBlocker = `statement ~* '^blocker:[[:space:]]*[^[:space:]]' AND invalidated_at IS NULL
 AND (agent IS NULL OR agent_state IN ('verified','approved'))`
const projectTimelineOrder = `occurred_at DESC NULLS LAST,source,memory`
const projectTaskFields = `id,title,status,origin,due_at,has_prerequisite`

func (s *Service) ProjectTimeline(w http.ResponseWriter, r *http.Request, owner, id string) {
	params := r.URL.Query()
	view := params.Get("view")
	switch view {
	case "", "decisions", "current-decisions", "blockers", "backlog-items", "sources", "files", "agents", "agent-review":
	default:
		core.Fail(w, 400, "Choose a project timeline view")
		return
	}
	taskOffset, _ := strconv.Atoi(params.Get("task_offset"))
	entryQuery := strings.TrimSpace(params.Get("entry_query"))
	taskQuery := strings.TrimSpace(params.Get("task_query"))
	for _, query := range []string{entryQuery, taskQuery} {
		if len(query) > 240 || strings.ContainsRune(query, 0) {
			core.Fail(w, 400, "Provide a shorter project search")
			return
		}
	}
	kind, relationship, entityQuery, ok := RelatedEntityFilters(w, r)
	if !ok {
		return
	}
	core.QueryJSON(r.Context(), s.deps.DB, w, `WITH linked AS MATERIALIZED (`+RelatedSourcesSQL+`),
 filters AS (SELECT $5::text kind,$6::text relationship,$7::text name
 ), linked_decisions AS MATERIALIZED (
 SELECT d.id,d.owner,d.resolution,d.replacement,d.owner_confirmed FROM memory_decisions d
 WHERE d.owner=$1 AND d.id IN (
  SELECT m.id FROM memories m JOIN linked s ON (s.owner,s.id)=(m.owner,m.source)
  WHERE m.owner=$1 AND m.fact_type='decision' AND m.invalidated_at IS NULL
 )
 ), timeline AS MATERIALIZED (
 `+TimelineFields+`,s.connection,
 coalesce(m.fact_at,CASE WHEN s.kind IN('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL THEN NULL ELSE s.occurred_at END) AS recorded_at,
 CASE WHEN s.kind='local_file' THEN nullif(s.metadata->>'FilePath','') END AS file_path,
 CASE WHEN s.metadata->>'FileSection' ~ '^[0-9]{1,8}$' THEN (s.metadata->>'FileSection')::int END AS file_section,
 CASE WHEN s.metadata->>'FilePage' ~ '^[0-9]{1,8}$' THEN (s.metadata->>'FilePage')::int END AS file_page
 FROM linked s `+TimelineJoins+`
 LEFT JOIN linked_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 ), matches AS (
 SELECT * FROM timeline WHERE $9='' OR strpos(lower(title),lower($9))>0
 OR strpos(lower(statement),lower($9))>0 OR strpos(lower(body),lower($9))>0
 ), recorded_blockers AS (
 SELECT * FROM timeline WHERE `+recordedProjectBlocker+`
 ), visible AS (
 SELECT * FROM matches WHERE $4='' OR ($4='decisions' AND fact_type='decision')
 OR ($4='current-decisions' AND resolution='current' AND (agent IS NULL OR agent_state='approved'))
 OR ($4='backlog-items' AND fact_type='backlog_item' AND invalidated_at IS NULL)
 OR ($4='blockers' AND `+recordedProjectBlocker+`)
 UNION ALL
 SELECT * FROM (SELECT DISTINCT ON (source) * FROM matches WHERE $4='sources'
 OR ($4='files' AND (kind='local_file' OR kind='repository' OR agent IS NULL AND kind IN('issue','pull','commit')))
 OR ($4='agents' AND agent IS NOT NULL)
 OR ($4='agent-review' AND `+pendingAgentContribution+`)
 ORDER BY source,occurred_at DESC NULLS LAST,memory) one_per_source
 ), grouped_files AS (
 SELECT (array_agg(source ORDER BY file_section NULLS LAST,source))[1] AS representative,
 jsonb_agg(jsonb_build_object('source',source,'section',file_section,'page',file_page,
  'excerpt',CASE WHEN $9<>'' AND strpos(lower(body),lower($9))>0
   THEN substr(body,greatest(1,strpos(lower(body),lower($9))-40),160)
   ELSE left(body,160) END) ORDER BY file_section NULLS LAST,source) AS sections
 FROM visible WHERE $4 IN('sources','files') AND file_path IS NOT NULL
 GROUP BY connection,file_path
 ), project_status AS (
 SELECT statement,source FROM (
  SELECT statement,source,recorded_at,0 AS is_fallback,coalesce(memory::text,'') AS tie FROM timeline
  WHERE statement ~* '^status:[[:space:]]*\S' AND recorded_at IS NOT NULL
   AND invalidated_at IS NULL AND (agent IS NULL OR agent_state IN ('verified','approved'))
   AND coalesce(provenance,'')<>'assistant_claim' AND coalesce(decision_state,'')<>'proposal'
  UNION ALL
  SELECT fm.statement,s.id AS source,s.occurred_at AS recorded_at,1 AS is_fallback,'' AS tie
  FROM linked s
  CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(s.metadata#>'{FileNote,properties,status}','[]')) prop(status_value)
  CROSS JOIN LATERAL (
   SELECT CASE WHEN btrim(prop.status_value) ~* '^status:' THEN btrim(prop.status_value) ELSE 'Status: '||btrim(prop.status_value) END AS statement
  ) st
  CROSS JOIN LATERAL (
   SELECT st.statement,
    md5(regexp_replace(lower(btrim(st.statement)),'[[:space:][:punct:]]+',' ','g')) AS fact_key,
    md5(regexp_replace(lower(btrim('status: '||prop.status_value)),'[[:space:][:punct:]]+',' ','g')) AS raw_fact_key
   ) fm
  WHERE s.kind='local_file' AND btrim(prop.status_value)<>'' AND s.occurred_at IS NOT NULL
   AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=s.owner AND ms.source=s.id AND ms.fact_key IN('',fm.fact_key,fm.raw_fact_key))
   AND NOT EXISTS(SELECT 1 FROM memories m WHERE m.owner=s.owner AND m.source=s.id AND m.fact_key IN(fm.fact_key,fm.raw_fact_key) AND (m.invalidated_at IS NULL OR m.superseded_by IS NOT NULL OR m.provenance='user'))
 ) statuses
 ORDER BY recorded_at DESC,source,is_fallback,tie LIMIT 1
 ), project_objectives AS (
 SELECT DISTINCT ON (lower(statement)) source,left(statement,500) AS statement,recorded_at FROM (
  SELECT s.id AS source,btrim(goal.objective) AS statement,s.occurred_at AS recorded_at,true AS is_frontmatter
  FROM linked s
  CROSS JOIN LATERAL jsonb_array_elements_text(
   coalesce(s.metadata#>'{FileNote,properties,objective}','[]') ||
   coalesce(s.metadata#>'{FileNote,properties,objectives}','[]')
  ) goal(objective)
  WHERE btrim(goal.objective)<>''
  UNION ALL
  SELECT source,btrim(regexp_replace(statement,'^(?:objective|goal):[[:space:]]*','','i')) AS statement,recorded_at,false AS is_frontmatter
  FROM timeline
  WHERE statement ~* '^(?:objective|goal):[[:space:]]*\S' AND invalidated_at IS NULL
   AND (agent IS NULL OR agent_state IN ('verified','approved'))
   AND coalesce(provenance,'')<>'assistant_claim' AND coalesce(decision_state,'')<>'proposal'
 ) goals
 WHERE btrim(statement)<>''
 ORDER BY lower(statement),is_frontmatter DESC,recorded_at DESC NULLS LAST,source
 )
 SELECT jsonb_build_object('id',p.id,'name',p.name,
 'first_discussed',(SELECT min(occurred_at) FROM timeline),
 'known_status',(SELECT statement FROM project_status),
 'status_source',(SELECT source FROM project_status),
 'blockers',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY `+projectTimelineOrder+`) FROM (
 SELECT statement,source,title,occurred_at,memory FROM recorded_blockers ORDER BY `+projectTimelineOrder+` LIMIT 8) item),'[]'),
 'backlog_items',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY item.statement,item.memory) FROM (
 SELECT statement,source,title,memory FROM timeline WHERE fact_type='backlog_item' AND invalidated_at IS NULL
 ORDER BY statement,memory LIMIT 4) item),'[]'),
 'open_pulls',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY occurred_at DESC,source) FROM (
 SELECT s.id AS source,s.title,s.occurred_at FROM linked s
 WHERE s.kind='pull' AND s.metadata->>'State'='open'
 ORDER BY s.occurred_at DESC,s.id LIMIT 4) item),'[]'),
 'reported_follow_ups',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY occurred_at DESC,source) FROM (
 SELECT s.id AS source,s.title,s.occurred_at,c.provider AS agent,s.metadata->>'State' AS agent_state,
 left(coalesce(nullif(btrim(s.metadata#>>'{Handoff,next_action}'),''),btrim(s.metadata#>>'{Handoff,remaining}')),320) AS follow_up
 FROM linked s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.kind='agent_handoff' AND s.metadata->>'State' IN('agent_reported','verified')
 AND (nullif(btrim(s.metadata#>>'{Handoff,next_action}'),'') IS NOT NULL OR nullif(btrim(s.metadata#>>'{Handoff,remaining}'),'') IS NOT NULL)
 ORDER BY s.occurred_at DESC,s.id LIMIT 3) item),'[]'),
 'objectives',coalesce((SELECT jsonb_agg(to_jsonb(item)-'recorded_at' ORDER BY item.recorded_at DESC NULLS LAST,item.source,item.statement) FROM (
 SELECT source,statement,recorded_at FROM project_objectives ORDER BY recorded_at DESC NULLS LAST,source,statement LIMIT 8) item),'[]'),
 'related',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY item.kind,item.name,item.id) FROM (
 SELECT * FROM (`+RelatedEntityRowsSQL+`) rows ORDER BY kind,name,id LIMIT 12) item),'[]'),
 'events',coalesce((SELECT jsonb_agg(to_jsonb(e) ORDER BY `+projectTimelineOrder+`) FROM (
 SELECT `+timelineResponseFields+`,sections
 FROM visible LEFT JOIN grouped_files ON representative=source
 WHERE $4 NOT IN('sources','files') OR file_path IS NULL OR representative IS NOT NULL
 ORDER BY `+projectTimelineOrder+` LIMIT 50 OFFSET $3)e),'[]')) || work.data
 FROM entities p CROSS JOIN LATERAL (
  WITH project_tasks AS (
   SELECT t.id,t.title,t.status,t.origin,t.priority,t.due_at,t.updated_at,
   EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
    WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed') AS has_prerequisite,
   CASE WHEN t.status='blocked' THEN 0 WHEN t.status IN('open','in_progress','waiting','awaiting_review') THEN 1 ELSE 2 END AS group_order
   FROM tasks t WHERE t.owner=$1 AND lower(t.project)=p.identifier
   AND ($10='' OR strpos(lower(t.title),lower($10))>0 OR strpos(lower(t.description),lower($10))>0)
  )
  SELECT jsonb_build_object(
   'tasks',coalesce((SELECT jsonb_agg(to_jsonb(item)-'group_order'-'updated_at' ORDER BY group_order,updated_at DESC,id) FROM (
    SELECT `+projectTaskFields+`,group_order,updated_at FROM project_tasks
    ORDER BY group_order,updated_at DESC,id LIMIT 25 OFFSET $8
   ) item),'[]'),
   'open_task_count',(SELECT count(*) FROM project_tasks WHERE group_order<2),
   'next_tasks',coalesce((SELECT jsonb_agg(to_jsonb(item)-'priority'-'updated_at' ORDER BY priority,due_at NULLS LAST,updated_at DESC,id) FROM (
    SELECT `+projectTaskFields+`,priority,updated_at FROM project_tasks WHERE status IN('open','in_progress') AND NOT has_prerequisite
    ORDER BY priority,due_at NULLS LAST,updated_at DESC,id LIMIT 4
   ) item),'[]'),
   'blocked_tasks',coalesce((SELECT jsonb_agg(to_jsonb(item)-'priority' ORDER BY priority,due_at NULLS LAST,id) FROM (
    SELECT `+projectTaskFields+`,priority FROM project_tasks
    WHERE status='blocked' OR (status IN('in_progress','open') AND has_prerequisite)
    ORDER BY priority,due_at NULLS LAST,id LIMIT 4
   ) item),'[]')
  ) data
 ) work WHERE p.owner=$1 AND p.id=$2 AND p.kind IN('project','repository')`, owner, id, core.QueryOffset(r), view, kind, relationship, entityQuery, max(0, taskOffset), entryQuery, taskQuery)
}

func (s *Service) CorrectImportProject(w http.ResponseWriter, r *http.Request, owner, id string) {
	var p struct{ Project string }
	if !core.Decode(w, r, &p) {
		return
	}
	p.Project = strings.TrimSpace(p.Project)
	if p.Project != "" && !ProjectNameRE.MatchString(p.Project) {
		core.Fail(w, 400, "Enter a project name up to 120 characters")
		return
	}
	ctx := r.Context()
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
		core.Internal(w, err)
		return
	}
	var exists bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=$2 AND kind IN('ai_conversation','ai_summary','local_file','user_note') AND NOT suppressed)`, owner, id).Scan(&exists)
	if err != nil {
		core.Internal(w, err)
		return
	}
	if !exists {
		core.Fail(w, 404, "Imported source not found")
		return
	}
	_, err = tx.Exec(ctx, `WITH removed AS(DELETE FROM source_entities x USING entities e WHERE (x.owner,x.entity)=(e.owner,e.id)
 AND x.owner=$1 AND x.source=$2 AND x.relationship<>'excluded' AND e.kind IN('project','repository') RETURNING x.entity)
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,$2,entity,'excluded' FROM removed ON CONFLICT DO NOTHING`, owner, id)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE sources SET metadata=jsonb_set(metadata,'{ProjectReviewed}','true'::jsonb) WHERE owner=$1 AND id=$2`, owner, id)
	}
	if err == nil && p.Project != "" {
		err = LinkImportProject(ctx, tx, owner, id, p.Project, "confirmed")
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE memories SET fact_project=lower($3) WHERE owner=$1 AND source=$2 AND fact_key<>''`, owner, id, p.Project)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, true)
}

func (s *Service) AgentContributions(w http.ResponseWriter, r *http.Request, owner string) {
	params := r.URL.Query()
	if state := params.Get("state"); state != "" && state != "pending" {
		core.Fail(w, 400, "Choose pending contributions")
		return
	}
	project := params.Get("project")
	if project != "" && !core.UUIDRE.MatchString(project) {
		core.Fail(w, 400, "Choose a valid project")
		return
	}
	core.QueryJSON(r.Context(), s.deps.DB, w, `WITH timeline AS (
 `+TimelineFields+`,project.item AS project
 FROM sources s `+TimelineJoins+`
 LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 JOIN LATERAL (
  SELECT e.id,jsonb_build_object('id',e.id,'name',e.name) AS item
  FROM source_entities x JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity)
  WHERE (x.owner,x.source)=(s.owner,s.id) AND e.kind IN('project','repository')
  AND x.relationship IN('agent_reported','confirmed') AND `+core.ActiveRelationship+`
  ORDER BY (x.relationship='confirmed') DESC,e.id LIMIT 1
 ) project ON ($3='' OR project.id=nullif($3,'')::uuid)
 WHERE s.owner=$1 AND NOT s.suppressed
 AND (s.kind,s.metadata->>'State') IN(('agent_handoff','agent_reported'),('agent_decision','proposed'))
 ), pending AS (
  SELECT DISTINCT ON(source) * FROM timeline ORDER BY source,occurred_at DESC NULLS LAST,memory
 ), page AS (
  SELECT `+timelineResponseFields+`,project FROM pending
  ORDER BY occurred_at DESC NULLS LAST,source LIMIT 50 OFFSET $2
 )
 SELECT jsonb_build_object('count',(SELECT count(*) FROM pending),'events',
 coalesce((SELECT jsonb_agg(to_jsonb(page) ORDER BY occurred_at DESC NULLS LAST,source) FROM page),'[]'))`,
		owner, core.QueryOffset(r), project)
}

var (
	ProjectSlotDurationRE   = regexp.MustCompile(`(?i)\b(?:schedule|reserve|block|book)\b[^.!?]*?\b([0-9]{1,4})[- ]+(minute|hour)s?\b`)
	ReviewLimitationHeading = regexp.MustCompile(`(?i)\b(?:limitations?|unmeasured|unverified|not verified)\b`)
	ReviewNamedExperiment   = regexp.MustCompile(`(?i)\b(?:current|latest) ([^.,;!?]{3,100}?) experiment\b`)
	ChecklistReplyRE        = regexp.MustCompile(`^(\d+)\s*(?:[.):-]\s*)?(.*)$`)
)

func ProjectReviewDuration(goal string) (time.Duration, error) {
	match := ProjectSlotDurationRE.FindStringSubmatch(goal)
	if match == nil {
		return 30 * time.Minute, nil
	}
	amount, _ := strconv.Atoi(match[1])
	duration := time.Duration(amount) * time.Minute
	if strings.EqualFold(match[2], "hour") {
		duration *= 60
	}
	if duration <= 0 || duration > 8*time.Hour {
		return 0, errors.New("Choose a work session between one minute and eight hours")
	}
	return duration, nil
}

type ReviewSource struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Hash         string `json:"-"`
	DecisionHash string `json:"-"`
}

type ReviewEntry struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	Kind     string      `json:"kind"`
	State    string      `json:"state,omitempty"`
	Heading  string      `json:"heading,omitempty"`
	Passage  string      `json:"passage,omitempty"`
	SourceID string      `json:"-"`
	Task     *ReviewTask `json:"-"`
}

type ReviewDocument struct {
	Body    string
	Entries []ReviewEntry
	Used    map[string]bool
	Tasks   map[string]string
}

type ReviewRecord struct {
	ReviewSource
	Kind, State, Body string
	ContentHash       string `json:"hash"`
	Superseded        []string
	SupersededHash    string `json:"decision_hash"`
}

type ReviewTask struct{ ID, Title, Status, Hash string }

const ProjectReviewTaskScope = `t.owner=e.owner AND t.origin NOT IN('demo','gmail','calendar')
 AND t.status NOT IN('dismissed','historical_candidate','suggested')
 AND ((lower(t.project)=lower(e.identifier) AND (t.origin='manual' OR EXISTS(
 SELECT 1 FROM task_events ev WHERE (ev.owner,ev.task)=(t.owner,t.id) AND ev.reason='Task title edited by owner')))
 OR EXISTS(SELECT 1 FROM task_evidence te
 JOIN source_entities x ON (x.owner,x.source)=(te.owner,te.source)
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 JOIN entities linked_project ON (linked_project.owner,linked_project.id)=(x.owner,x.entity)
 WHERE (te.owner,te.task)=(t.owner,t.id) AND NOT s.suppressed AND linked_project.kind IN('project','repository')
 AND s.kind IN('local_file','issue','pull','agent_handoff','agent_decision','ai_conversation','ai_summary','user_note')
 AND (s.kind NOT IN('ai_conversation','ai_summary') OR coalesce(s.metadata->>'Role','') NOT IN('structure','system','tool','developer'))
 AND ` + core.ActiveRelationship + `
 AND (x.entity=e.id OR (lower(t.project)=lower(e.identifier) AND NOT EXISTS (SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(s.owner,s.id,e.id) AND excluded.relationship='excluded')))))`

const ProjectReviewTaskHash = `encode(sha256(convert_to(jsonb_build_array(t.title,t.status,t.updated_at AT TIME ZONE 'UTC')::text,'UTF8')),'hex')`

const ProjectReviewSupersessions = `SELECT coalesce(jsonb_agg(DISTINCT m.statement ORDER BY m.statement),'[]') AS statements
 FROM memories m JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE (m.owner,m.source,m.fact_project)=(s.owner,s.id,e.identifier) AND d.resolution='superseded'`

const CurrentAuthoredNote = `SELECT m.statement FROM memories m WHERE s.kind='user_note'
 AND (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL AND m.provenance='user'
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=m.owner AND ms.source=m.source AND ms.fact_key IN('',m.fact_key))
 ORDER BY m.created_at DESC,m.id LIMIT 1`

const ProjectReviewDecisionHash = `encode(sha256(convert_to(CASE
 WHEN note.statement IS NOT NULL AND note.statement<>s.body
 THEN jsonb_build_array(decisions.statements,note.statement)::text
 ELSE decisions.statements::text END,'UTF8')),'hex')`

func (s *ReviewRecord) OmitSuperseded() {
	if len(s.Superseded) == 0 {
		return
	}
	superseded := func(line string) bool {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-* "))
		return slices.Contains(s.Superseded, line) || slices.Contains(s.Superseded, core.Truncate(line, 1000))
	}
	s.Body = strings.Join(slices.DeleteFunc(strings.Split(s.Body, "\n"), superseded), "\n")
	if superseded(s.Title) {
		s.Title = "Project evidence"
	}
}

type ChecklistFile struct{ ID, Title, URL, Path string }

func ChecklistChoices(project string, files []ChecklistFile) string {
	var message strings.Builder
	message.WriteString("Which checklist should I update for " + project + "? Reply with the number or path.")
	for i, file := range files {
		fmt.Fprintf(&message, "\n%d. %s", i+1, file.Path)
	}
	return message.String()
}

func ChooseChecklist(files []ChecklistFile, choice string) (ChecklistFile, bool) {
	choice = strings.TrimRight(strings.TrimSpace(choice), ".!?")
	if choice == "" {
		if len(files) == 1 {
			return files[0], true
		}
		return ChecklistFile{}, false
	}
	if match := ChecklistReplyRE.FindStringSubmatch(choice); match != nil {
		n, _ := strconv.Atoi(match[1])
		rest := strings.TrimSpace(match[2])
		if n >= 1 && n <= len(files) && (rest == "" || rest == files[n-1].Path || strings.HasSuffix(files[n-1].Path, "/"+rest)) {
			return files[n-1], true
		}
		if rest != "" {
			choice = rest
		}
	}
	var exact, suffix []ChecklistFile
	for _, file := range files {
		if file.Path == choice {
			exact = append(exact, file)
		} else if strings.HasSuffix(file.Path, "/"+choice) {
			suffix = append(suffix, file)
		}
	}
	if len(exact) == 1 {
		return exact[0], true
	}
	if len(exact) == 0 && len(suffix) == 1 {
		return suffix[0], true
	}
	return ChecklistFile{}, false
}

func FocusReviewEvidence(goal string, tasks []ReviewTask, sources []ReviewRecord) ([]ReviewTask, []ReviewRecord) {
	focus := ReviewNamedExperiment.FindStringSubmatch(goal)
	if focus == nil {
		return tasks, sources
	}
	terms := EvidenceTerms(focus[1], nil)
	if len(terms) == 0 {
		return tasks, sources
	}
	minimum := min(2, len(terms))
	matches := func(text string) bool {
		count := 0
		for _, term := range terms {
			if IncludesTerms(text, []string{term}) {
				count++
			}
		}
		return count >= minimum
	}
	sources = slices.DeleteFunc(sources, func(s ReviewRecord) bool { return !matches(s.Title + " " + s.Body) })
	if slices.ContainsFunc(sources, func(s ReviewRecord) bool { return s.Kind == "local_file" }) {
		sources = slices.DeleteFunc(sources, func(s ReviewRecord) bool { return s.Kind == "pull" && s.State == "closed" })
	}
	return slices.DeleteFunc(tasks, func(t ReviewTask) bool { return !matches(t.Title) }), sources
}

func ReviewEntries(tasks []ReviewTask, sources []ReviewRecord) []ReviewEntry {
	entries := make([]ReviewEntry, 0, 32)
	appendEntry := func(entry ReviewEntry) {
		entry.ID = fmt.Sprintf("E%d", len(entries)+1)
		entries = append(entries, entry)
	}
	for _, task := range tasks[:min(len(tasks), 10)] {
		appendEntry(ReviewEntry{Title: task.Title, Kind: "Tracked task", State: task.Status, Task: &task})
	}
	for _, s := range sources {
		if len(entries) >= 32 {
			break
		}
		label := strings.ReplaceAll(s.Kind, "_", " ")
		switch s.Kind {
		case "agent_handoff":
			if s.State == "verified" {
				label += " (verified)"
			} else {
				label += " (reported)"
			}
		case "agent_decision":
			if s.State == "approved" {
				label += " (approved)"
			} else {
				label += " (proposed)"
			}
		case "ai_conversation", "ai_summary":
			label += " (reported)"
		}
		if (s.Kind == "issue" || s.Kind == "pull") && (s.State == "open" || s.State == "closed") {
			appendEntry(ReviewEntry{Title: s.Title, Kind: "GitHub " + label, State: s.State, SourceID: s.ID})
		}
		heading, added := "", 0
		for _, block := range strings.Split(strings.ReplaceAll(s.Body, "\r\n", "\n"), "\n\n") {
			if len(entries) >= 32 || added == 4 {
				break
			}
			block = strings.TrimSpace(block)
			if strings.HasPrefix(block, "#") && !strings.Contains(block, "\n") {
				heading = strings.TrimSpace(strings.TrimLeft(block, "#"))
				continue
			}
			if len(block) < 24 || len(block) > 1200 || !strings.ContainsAny(block[len(block)-1:], ".!?") ||
				ImportProjectRE.MatchString(block) || strings.Contains(block, "```") || strings.Contains(block, "~~~") || strings.HasPrefix(block, "|") {
				continue
			}
			appendEntry(ReviewEntry{Title: s.Title, Kind: label, Heading: core.Truncate(heading, 160), Passage: block, SourceID: s.ID})
			added++
		}
	}
	return entries
}

const (
	reviewStart = "<!-- continuum:project-review -->"
	reviewEnd   = "<!-- /continuum:project-review -->"
)

func RenderProjectReview(doc *ReviewDocument, ids []string) (string, error) {
	if len(ids) == 0 || len(ids) > 8 {
		return "", errors.New("The planner did not select enough cited project evidence")
	}
	byID := map[string]ReviewEntry{}
	for _, entry := range doc.Entries {
		byID[entry.ID] = entry
	}
	var items, excerpts []string
	used := make(map[string]bool)
	tasks := make(map[string]string)
	plain := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]")
	selected := make([]ReviewEntry, 0, len(ids))
	for _, id := range ids {
		entry, ok := byID[id]
		if !ok {
			return "", errors.New("The planner selected unknown or duplicate project evidence")
		}
		delete(byID, id)
		if entry.SourceID != "" {
			used[entry.SourceID] = true
		}
		if entry.Task != nil {
			tasks[entry.Task.ID] = entry.Task.Hash
		}
		selected = append(selected, entry)
	}
	for _, entry := range doc.Entries {
		if _, unselected := byID[entry.ID]; unselected && used[entry.SourceID] && ReviewLimitationHeading.MatchString(entry.Heading) {
			selected = append(selected, entry)
		}
	}
	for _, entry := range selected {
		title := plain.Replace(strings.Join(strings.Fields(entry.Title), " "))
		if entry.Passage != "" {
			if entry.Heading != "" {
				title += " / " + plain.Replace(entry.Heading)
			}
			excerpts = append(excerpts, "- **"+title+"** ("+entry.Kind+")\n  > "+strings.ReplaceAll(plain.Replace(entry.Passage), "\n", "\n  > "))
		} else if entry.Kind != "Tracked task" && entry.State == "closed" {
			excerpts = append(excerpts, "- **"+title+"** ("+entry.Kind+" · closed)")
		} else {
			check := " "
			if entry.Kind == "Tracked task" && entry.State == "completed" {
				check = "x"
			}
			items = append(items, "- ["+check+"] "+title+" ("+entry.Kind+" · "+strings.ReplaceAll(entry.State, "_", " ")+")")
		}
	}
	section := reviewStart + "\n## Project review\n"
	if len(items) > 0 {
		section += "\n### Tracked work\n\n" + strings.Join(items, "\n") + "\n"
	}
	if len(excerpts) > 0 {
		section += "\n### Source excerpts\n\n" + strings.Join(excerpts, "\n\n") + "\n"
	}
	section += reviewEnd
	before, after, found := strings.Cut(doc.Body, reviewStart)
	if !found && !strings.Contains(doc.Body, reviewEnd) {
		doc.Used, doc.Tasks = used, tasks
		return doc.Body + "\n\n" + section + "\n", nil
	}
	_, suffix, ends := strings.Cut(after, reviewEnd)
	if !ends || strings.Count(doc.Body, reviewStart) != 1 || strings.Count(doc.Body, reviewEnd) != 1 {
		return "", errors.New("The checklist has an incomplete project review section")
	}
	doc.Used, doc.Tasks = used, tasks
	return before + section + suffix, nil
}
