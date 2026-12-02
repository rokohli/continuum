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
 WHERE e.owner=$1 AND e.kind IN ('repository','project') AND NOT s.suppressed AND x.relationship<>'excluded'
 GROUP BY e.id ORDER BY e.name,e.id LIMIT 100 OFFSET $2)p`, uid(r), queryOffset(r))
}

func (a *app) projectTimeline(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `WITH linked AS (
 SELECT DISTINCT s.* FROM source_entities x JOIN sources s ON (x.owner,x.source)=(s.owner,s.id)
 WHERE x.owner=$1 AND x.entity=$2 AND x.relationship<>'excluded' AND NOT s.suppressed
 ), timeline AS(
 SELECT s.id AS source,s.title,s.body,s.url,s.kind,CASE WHEN s.kind='agent_handoff' THEN c.provider END AS agent,
 CASE WHEN s.kind='agent_handoff' THEN s.metadata->'Handoff' END AS handoff,
 CASE WHEN s.kind='agent_handoff' THEN s.metadata->>'Session' END AS agent_session,
 coalesce(m.fact_at,CASE
 WHEN s.kind IN ('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL OR s.kind='local_file' AND m.id IS NOT NULL THEN NULL
 ELSE s.occurred_at END) AS occurred_at,
 m.id AS memory,m.statement,m.fact_type,m.decision_state,d.resolution,d.replacement
 FROM linked s LEFT JOIN memories m ON (m.owner,m.source)=(s.owner,s.id) AND (m.invalidated_at IS NULL OR m.fact_type='decision')
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id))
 SELECT jsonb_build_object('id',p.id,'name',p.name,
 'first_discussed',(SELECT min(occurred_at) FROM timeline),
 'known_status',(SELECT statement FROM timeline WHERE statement ~* '^(status|blocker):' AND occurred_at IS NOT NULL ORDER BY occurred_at DESC LIMIT 1),
 'events',coalesce((SELECT jsonb_agg(to_jsonb(e)) FROM (
 SELECT source,title,left(body,1600) body,url,kind,agent,handoff,agent_session,occurred_at,memory,statement,fact_type,decision_state,resolution,replacement
 FROM timeline ORDER BY occurred_at DESC NULLS LAST,source,memory LIMIT 50 OFFSET $3)e),'[]'),
 'tasks',coalesce((SELECT jsonb_agg(to_jsonb(t)) FROM (
 SELECT id,title,status,origin FROM tasks WHERE owner=$1 AND lower(project)=p.identifier ORDER BY updated_at DESC LIMIT 25)t),'[]'))
 FROM entities p WHERE p.owner=$1 AND p.id=$2 AND p.kind IN('project','repository')`, uid(r), sqlID(r), queryOffset(r))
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
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=$2 AND kind IN('ai_conversation','ai_summary','local_file') AND NOT suppressed)`, owner, id).Scan(&exists)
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
