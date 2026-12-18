package main

import (
	"net/http"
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
 m.id AS memory,m.statement,m.fact_type,m.decision_state,d.resolution,d.replacement,d.owner_confirmed,m.invalidated_at
`
const timelineJoins = ` LEFT JOIN memories m ON (m.owner,m.source)=(s.owner,s.id) AND (m.invalidated_at IS NULL OR m.fact_type='decision')
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)`
const timelineResponseFields = `source,title,left(body,1600) body,url,kind,agent,handoff,agent_session,agent_state,occurred_at,memory,statement,fact_type,decision_state,resolution,replacement,owner_confirmed`
const pendingAgentContribution = `(kind,agent_state) IN(('agent_handoff','agent_reported'),('agent_decision','proposed'))`

func (a *app) projectTimeline(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	if view != "" && view != "decisions" && view != "sources" && view != "files" && view != "agents" && view != "agent-review" {
		fail(w, 400, "Choose a project timeline view")
		return
	}
	kind, relationship, entityQuery, ok := relatedEntityFilters(w, r)
	if !ok {
		return
	}
	a.query(w, r, `WITH linked AS (`+relatedSources+`),
 filters AS (SELECT $5::text kind,$6::text relationship,$7::text name
 ), timeline AS(
 `+timelineFields+` FROM linked s `+timelineJoins+`
 ), visible AS (
 SELECT * FROM timeline WHERE $4='' OR ($4='decisions' AND fact_type='decision')
 UNION ALL
 SELECT * FROM (SELECT DISTINCT ON (source) * FROM timeline WHERE $4='sources'
 OR ($4='files' AND (kind='local_file' OR kind='repository' OR agent IS NULL AND kind IN('issue','pull','commit')))
 OR ($4='agents' AND agent IS NOT NULL)
 OR ($4='agent-review' AND `+pendingAgentContribution+`)
 ORDER BY source,occurred_at DESC NULLS LAST,memory) one_per_source
 ), project_status AS (
 SELECT statement,source FROM timeline WHERE statement ~* '^status:' AND occurred_at IS NOT NULL
 AND invalidated_at IS NULL ORDER BY occurred_at DESC,source,memory LIMIT 1
 )
 SELECT jsonb_build_object('id',p.id,'name',p.name,
 'first_discussed',(SELECT min(occurred_at) FROM timeline),
 'known_status',(SELECT statement FROM project_status),
 'status_source',(SELECT source FROM project_status),
 'blockers',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY item.occurred_at DESC,item.source,item.memory) FROM (
 SELECT statement,source,occurred_at,memory FROM timeline WHERE statement ~* '^blocker:' AND occurred_at IS NOT NULL
 AND invalidated_at IS NULL ORDER BY occurred_at DESC,source,memory LIMIT 8) item),'[]'),
 'objectives',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY item.source,item.statement) FROM (
 SELECT DISTINCT s.id AS source,left(objective,500) AS statement FROM linked s
 CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(s.metadata#>'{FileNote,properties,objective}','[]')) goal(objective)
 ORDER BY s.id,statement LIMIT 8) item),'[]'),
 'related',coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY item.kind,item.name,item.id) FROM (
 SELECT * FROM (`+relatedEntityRows+`) rows ORDER BY kind,name,id LIMIT 12) item),'[]'),
 'events',coalesce((SELECT jsonb_agg(to_jsonb(e)) FROM (
 SELECT `+timelineResponseFields+`
 FROM visible ORDER BY occurred_at DESC NULLS LAST,source,memory LIMIT 50 OFFSET $3)e),'[]'),
 'tasks',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'title',t.title,'status',t.status,'origin',t.origin)
 ORDER BY t.group_order,t.updated_at DESC,t.id) FROM (
 SELECT id,title,status,origin,updated_at,CASE WHEN status='blocked' THEN 0
 WHEN status IN('open','in_progress','waiting','awaiting_review') THEN 1 ELSE 2 END AS group_order
 FROM tasks WHERE owner=$1 AND lower(project)=p.identifier ORDER BY group_order,updated_at DESC,id LIMIT 25)t),'[]'))
 FROM entities p WHERE p.owner=$1 AND p.id=$2 AND p.kind IN('project','repository')`, uid(r), sqlID(r), queryOffset(r), view, kind, relationship, entityQuery)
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
