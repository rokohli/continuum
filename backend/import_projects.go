package main

import (
	"net/http"
	"strconv"
	"strings"
)

func (a *app) importProjects(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(p)),'[]') FROM (
 SELECT e.id,e.name,e.kind,count(DISTINCT s.id) evidence_count,
 min(s.occurred_at) FILTER(WHERE s.kind NOT IN ('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL) first_discussed
 FROM entities e JOIN source_entities x ON (x.owner,x.entity)=(e.owner,e.id)
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE e.owner=$1 AND e.kind IN ('repository','project') AND NOT s.suppressed AND `+activeRelationship+`
 GROUP BY e.id ORDER BY e.name,e.id LIMIT 100 OFFSET $2)p`, uid(r), queryOffset(r))
}

const relatedSources = `SELECT DISTINCT s.* FROM source_entities x JOIN sources s ON (x.owner,x.source)=(s.owner,s.id)
 WHERE x.owner=$1 AND x.entity=$2 AND NOT s.suppressed AND ` + activeRelationship

const activeRelationship = `x.relationship<>'excluded' AND (x.relationship='confirmed' OR NOT EXISTS(
 SELECT 1 FROM source_entities excluded WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity)
 AND excluded.relationship='excluded'))`

const relatedEntityRows = `SELECT DISTINCT ON (e.id) e.id,e.name,e.kind,x.relationship,s.id AS source,s.title AS source_title,
 CASE WHEN s.kind NOT IN('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL THEN s.occurred_at END AS occurred_at
 FROM linked s JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id)
 JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity)
 CROSS JOIN filters f
 WHERE e.id<>p.id AND e.kind IN('person','project','repository') AND ` + activeRelationship + `
 AND (f.kind='' OR e.kind=f.kind) AND (f.relationship='' OR x.relationship=f.relationship)
 AND (f.name='' OR strpos(lower(e.name),lower(f.name))>0)
 ORDER BY e.id,s.occurred_at DESC,s.id,x.relationship`

func relatedEntityFilters(w http.ResponseWriter, r *http.Request) (kind, relationship, name string, ok bool) {
	params := r.URL.Query()
	kind, relationship = params.Get("entity_kind"), params.Get("relationship")
	name = strings.TrimSpace(params.Get("entity_query"))
	if len(name) > 240 || strings.ContainsRune(name, 0) {
		fail(w, 400, "Provide a shorter related entity search")
		return "", "", "", false
	}
	switch kind {
	case "", "person", "project", "repository":
	default:
		fail(w, 400, "Choose a related entity type")
		return "", "", "", false
	}
	switch relationship {
	case "", "confirmed", "references", "import", "agent_reported":
	default:
		fail(w, 400, "Choose a source link type")
		return "", "", "", false
	}
	return kind, relationship, name, true
}

func (a *app) entityRelated(w http.ResponseWriter, r *http.Request) {
	if !uuidRE.MatchString(sqlID(r)) {
		fail(w, 404, "Entity not found")
		return
	}
	kind, relationship, name, ok := relatedEntityFilters(w, r)
	if !ok {
		return
	}
	a.query(w, r, `WITH linked AS (`+relatedSources+`),
 filters AS (SELECT $3::text kind,$4::text relationship,$5::text name)
 SELECT jsonb_build_object('id',p.id,'name',p.name,'kind',p.kind,'related',page.items-12,
 'has_more',jsonb_array_length(page.items)>12)
 FROM entities p CROSS JOIN LATERAL (
 SELECT coalesce(jsonb_agg(to_jsonb(item)||to_jsonb(evidence) ORDER BY item.kind,item.name,item.id),'[]') items
 FROM (SELECT * FROM (`+relatedEntityRows+`) rows ORDER BY kind,name,id LIMIT 13 OFFSET $6)item
 CROSS JOIN LATERAL (
  SELECT (array_agg(m.confidence ORDER BY m.created_at DESC,m.id))[1] AS evidence_confidence,
   coalesce(bool_or(d.resolution='needs_review'),false) AS evidence_conflict
  FROM memories m LEFT JOIN memory_decisions d USING(owner,id)
  WHERE m.owner=$1 AND m.source=item.source AND m.invalidated_at IS NULL
 ) evidence
 )page WHERE p.owner=$1 AND p.id=$2 AND p.kind IN('person','project','repository')`,
		uid(r), sqlID(r), kind, relationship, name, queryOffset(r))
}

const timelineFields = ` SELECT s.id AS source,s.title,s.body,s.url,s.kind,CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN c.provider END AS agent,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata->'Handoff' END AS handoff,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata->>'Session' END AS agent_session,
 CASE WHEN s.kind IN('agent_handoff','agent_decision') THEN s.metadata->>'State' END AS agent_state,
 coalesce(m.fact_at,CASE
 WHEN s.kind IN ('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL OR s.kind='local_file' AND m.id IS NOT NULL THEN NULL
 ELSE s.occurred_at END) AS occurred_at,
 m.id AS memory,m.statement,m.fact_type,m.decision_state,m.provenance,d.resolution,d.replacement,d.owner_confirmed,m.invalidated_at
`
const timelineJoins = ` LEFT JOIN memories m ON (m.owner,m.source)=(s.owner,s.id) AND (m.invalidated_at IS NULL OR m.fact_type='decision')
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)`
const timelineResponseFields = `source,title,left(body,1600) body,url,kind,agent,handoff,agent_session,agent_state,occurred_at,memory,statement,fact_type,decision_state,resolution,replacement,owner_confirmed`
const pendingAgentContribution = `(kind,agent_state) IN(('agent_handoff','agent_reported'),('agent_decision','proposed'))`
const recordedProjectBlocker = `statement ~* '^blocker:[[:space:]]*[^[:space:]]' AND invalidated_at IS NULL
 AND (agent IS NULL OR agent_state IN ('verified','approved'))`
const projectTimelineOrder = `occurred_at DESC NULLS LAST,source,memory`
const projectTaskFields = `id,title,status,origin,due_at,has_prerequisite`

func (a *app) projectTimeline(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	view := params.Get("view")
	switch view {
	case "", "decisions", "current-decisions", "blockers", "backlog-items", "sources", "files", "agents", "agent-review":
	default:
		fail(w, 400, "Choose a project timeline view")
		return
	}
	taskOffset, _ := strconv.Atoi(params.Get("task_offset"))
	entryQuery := strings.TrimSpace(params.Get("entry_query"))
	taskQuery := strings.TrimSpace(params.Get("task_query"))
	for _, query := range []string{entryQuery, taskQuery} {
		if len(query) > 240 || strings.ContainsRune(query, 0) {
			fail(w, 400, "Provide a shorter project search")
			return
		}
	}
	kind, relationship, entityQuery, ok := relatedEntityFilters(w, r)
	if !ok {
		return
	}
	a.query(w, r, `WITH linked AS MATERIALIZED (`+relatedSources+`),
 filters AS (SELECT $5::text kind,$6::text relationship,$7::text name
 ), linked_decisions AS MATERIALIZED (
 SELECT d.id,d.owner,d.resolution,d.replacement,d.owner_confirmed FROM memory_decisions d
 WHERE d.owner=$1 AND d.id IN (
  SELECT m.id FROM memories m JOIN linked s ON (s.owner,s.id)=(m.owner,m.source)
  WHERE m.owner=$1 AND m.fact_type='decision' AND m.invalidated_at IS NULL
 )
 ), timeline AS MATERIALIZED (
 `+timelineFields+`,s.connection,
 coalesce(m.fact_at,CASE WHEN s.kind IN('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL THEN NULL ELSE s.occurred_at END) AS recorded_at,
 CASE WHEN s.kind='local_file' THEN nullif(s.metadata->>'FilePath','') END AS file_path,
 CASE WHEN s.metadata->>'FileSection' ~ '^[0-9]{1,8}$' THEN (s.metadata->>'FileSection')::int END AS file_section,
 CASE WHEN s.metadata->>'FilePage' ~ '^[0-9]{1,8}$' THEN (s.metadata->>'FilePage')::int END AS file_page
 FROM linked s `+timelineJoins+`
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
 SELECT * FROM (`+relatedEntityRows+`) rows ORDER BY kind,name,id LIMIT 12) item),'[]'),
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
 ) work WHERE p.owner=$1 AND p.id=$2 AND p.kind IN('project','repository')`, uid(r), sqlID(r), queryOffset(r), view, kind, relationship, entityQuery, max(0, taskOffset), entryQuery, taskQuery)
}

func (a *app) correctImportProject(w http.ResponseWriter, r *http.Request) {
	var p struct{ Project string }
	if !decode(w, r, &p) {
		return
	}
	p.Project = strings.TrimSpace(p.Project)
	if p.Project != "" && !projectName.MatchString(p.Project) {
		fail(w, 400, "Enter a project name up to 120 characters")
		return
	}
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var exists bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=$2 AND kind IN('ai_conversation','ai_summary','local_file','user_note') AND NOT suppressed)`, owner, id).Scan(&exists)
	if err != nil {
		internal(w, err)
		return
	}
	if !exists {
		fail(w, 404, "Imported source not found")
		return
	}
	_, err = tx.Exec(ctx, `WITH removed AS(DELETE FROM source_entities x USING entities e WHERE (x.owner,x.entity)=(e.owner,e.id)
 AND x.owner=$1 AND x.source=$2 AND x.relationship<>'excluded' AND e.kind IN('project','repository') RETURNING x.entity)
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,$2,entity,'excluded' FROM removed ON CONFLICT DO NOTHING`, owner, id)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE sources SET metadata=jsonb_set(metadata,'{ProjectReviewed}','true'::jsonb) WHERE owner=$1 AND id=$2`, owner, id)
	}
	if err == nil && p.Project != "" {
		err = linkImportProject(ctx, tx, owner, id, p.Project, "confirmed")
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE memories SET fact_project=lower($3) WHERE owner=$1 AND source=$2 AND fact_key<>''`, owner, id, p.Project)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, true)
}

func (a *app) agentContributions(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	if state := params.Get("state"); state != "" && state != "pending" {
		fail(w, 400, "Choose pending contributions")
		return
	}
	project := params.Get("project")
	if project != "" && !uuidRE.MatchString(project) {
		fail(w, 400, "Choose a valid project")
		return
	}
	a.query(w, r, `WITH timeline AS (
 `+timelineFields+`,project.item AS project
 FROM sources s `+timelineJoins+`
 LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 JOIN LATERAL (
  SELECT e.id,jsonb_build_object('id',e.id,'name',e.name) AS item
  FROM source_entities x JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity)
  WHERE (x.owner,x.source)=(s.owner,s.id) AND e.kind IN('project','repository')
  AND x.relationship IN('agent_reported','confirmed') AND `+activeRelationship+`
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
		uid(r), queryOffset(r), project)
}
