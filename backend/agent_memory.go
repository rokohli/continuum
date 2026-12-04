package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

var memoryAgentNames = map[string]string{"codex": "Codex", "claude-code": "Claude Code"}

func (a *app) agentMemoryGrants(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(g) ORDER BY g.expires_at DESC),'[]') FROM (
 SELECT agent,project,expires_at FROM agent_memory_grants WHERE owner=$1)g`, uid(r))
}

func (a *app) agentMemoryGrant(w http.ResponseWriter, r *http.Request) {
	agent := r.PathValue("agent")
	if agent == "" {
		agent = "codex"
	}
	label, ok := memoryAgentNames[agent]
	if !ok {
		fail(w, 404, "Agent memory provider not found")
		return
	}
	ctx, owner, project := r.Context(), uid(r), sqlID(r)
	grantScope := project
	if project == "" {
		grantScope = "all projects"
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var token string
	status := http.StatusOK
	event := "Revoked " + label + " memory grant for " + grantScope
	if r.Method == http.MethodDelete {
		_, err = tx.Exec(ctx, `DELETE FROM agent_memory_grants WHERE owner=$1 AND project IS NOT DISTINCT FROM nullif($2,'')::uuid AND agent=$3`, owner, project, agent)
	} else {
		var input struct{ TokenHash string }
		if r.ContentLength != 0 && !decode(w, r, &input) {
			return
		}
		if input.TokenHash == "" {
			token = randomToken()
			input.TokenHash = digest([]byte(token))
		} else if raw, err := hex.DecodeString(input.TokenHash); err != nil || len(raw) != 32 || input.TokenHash != strings.ToLower(input.TokenHash) {
			fail(w, 400, "Invalid agent connection request")
			return
		}
		status = http.StatusCreated
		event = "Issued " + label + " memory grant for " + grantScope
		var issued bool
		err = tx.QueryRow(ctx, `INSERT INTO agent_memory_grants(owner,project,agent,token_hash,expires_at)
 SELECT $1,nullif($2,'')::uuid,$3,$4,now()+interval '30 days'
 WHERE $2='' OR EXISTS(SELECT 1 FROM entities WHERE owner=$1 AND id=nullif($2,'')::uuid AND kind IN('project','repository'))
 ON CONFLICT(owner,project,agent) DO UPDATE SET token_hash=excluded.token_hash,expires_at=excluded.expires_at RETURNING true`, owner, project, agent, input.TokenHash).Scan(&issued)
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, 404, "Project not found")
			return
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, event)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	if token == "" {
		encode(w, status, true)
		return
	}
	encode(w, status, map[string]string{"token": token})
}

type agentHandoff struct {
	Title     string   `json:"title"`
	Summary   string   `json:"summary"`
	Artifacts []string `json:"artifacts,omitempty"`
	Tests     []string `json:"tests,omitempty"`
	Remaining string   `json:"remaining,omitempty"`
}

func agentReadEvent(agent, view, scope, project, session string, records ...json.RawMessage) string {
	event := memoryAgentNames[agent] + " read " + view + " (" + scope + ")"
	if project != "" {
		event += " · Project " + project
	}
	if session != "" {
		event += " · Session " + session
	}
	var evidence []string
	for _, raw := range records {
		var items []struct{ ID, Source string }
		if json.Unmarshal(raw, &items) != nil {
			continue
		}
		for _, item := range items {
			id := item.ID
			if id == "" {
				id = item.Source
			}
			if id != "" && !slices.Contains(evidence, id) {
				evidence = append(evidence, id)
			}
		}
	}
	if len(evidence) != 0 {
		event += " · Records " + strings.Join(evidence, ", ")
	}
	return event
}

func (a *app) agentMemory(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) != 43 || r.Header.Get("Origin") != "" {
		fail(w, 401, "Use an agent project token")
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var owner, project, name, agent string
	err = tx.QueryRow(ctx, `SELECT g.owner,coalesce(g.project::text,''),coalesce(e.name,''),g.agent FROM agent_memory_grants g LEFT JOIN entities e ON (g.owner,g.project)=(e.owner,e.id)
 WHERE g.token_hash=$1 AND g.expires_at>now() FOR SHARE OF g`, digest([]byte(token))).Scan(&owner, &project, &name, &agent)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 401, "Agent project token expired or was revoked")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if r.Method != http.MethodPost {
		scope := "project"
		if project == "" {
			scope = "all-projects"
		}
		result := map[string]any{"project": name, "project_id": project, "agent": agent, "scope": scope}
		if r.URL.Query().Get("binding") == "true" {
			encode(w, 200, result)
			return
		}
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		filter := strings.ToLower(r.URL.Query().Get("project"))
		view := r.URL.Query().Get("view")
		if view != "" && view != "handoffs" && view != "context" && view != "search" && view != "tasks" || len(query) > 240 || filter != "" && !uuidRE.MatchString(filter) {
			fail(w, 400, "Provide a valid project ID and up to 240 bytes of search text")
			return
		}
		session := strings.TrimSpace(r.Header.Get("X-Continuum-Agent-Session"))
		if len(session) > 120 || strings.ContainsFunc(session, unicode.IsControl) {
			fail(w, 400, "Provide a valid agent session label")
			return
		}
		if project != "" {
			if filter != "" && filter != project {
				fail(w, 403, "This token is limited to its approved project")
				return
			}
			filter = project
		}
		if view == "context" || view == "search" || view == "tasks" {
			if filter == "" {
				fail(w, 400, "Choose a project ID from the workspace context")
				return
			}
			if view == "search" && query == "" {
				fail(w, 400, "Provide search text")
				return
			}
			var tasks, memories, handoffs, decisions, matches json.RawMessage
			err = tx.QueryRow(ctx, `WITH project AS (
 SELECT id,identifier FROM entities WHERE owner=$1 AND id=$2::uuid AND kind IN('project','repository')
 ), visible_sources AS NOT MATERIALIZED (
 SELECT s.* FROM sources s WHERE s.owner=$1 AND NOT s.suppressed
 AND s.kind IN('local_file','issue','pull','agent_handoff','agent_decision','ai_conversation','ai_summary')
 AND EXISTS(SELECT 1 FROM source_entities x JOIN project p ON p.id=x.entity WHERE (x.owner,x.source)=(s.owner,s.id)
 AND x.relationship<>'excluded' AND (x.relationship='confirmed' OR NOT EXISTS(SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity) AND excluded.relationship='excluded')))
 ) SELECT
 (SELECT coalesce(jsonb_agg(to_jsonb(t)),'[]') FROM (
 SELECT t.id,t.title,t.status,t.due_at FROM tasks t
 WHERE t.owner=$1 AND t.origin NOT IN('demo','gmail','calendar')
 AND t.status IN('open','in_progress','waiting','awaiting_review','blocked')
 AND ((t.origin='manual' AND lower(t.project)=(SELECT lower(identifier) FROM project))
 OR EXISTS(SELECT 1 FROM task_evidence te JOIN visible_sources s ON (s.owner,s.id)=(te.owner,te.source)
 WHERE (te.owner,te.task)=(t.owner,t.id)))
 ORDER BY t.due_at NULLS LAST,t.updated_at DESC,t.id LIMIT 10)t),
 (SELECT coalesce(jsonb_agg(to_jsonb(m)),'[]') FROM (
 SELECT m.statement,m.decision_state,m.fact_type,s.id AS source,d.resolution,d.owner_confirmed FROM memories m
 JOIN visible_sources s ON (s.owner,s.id)=(m.owner,m.source)
 LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE m.owner=$1 AND m.invalidated_at IS NULL
 ORDER BY m.created_at DESC,m.id LIMIT 8)m),
 (SELECT coalesce(jsonb_agg(to_jsonb(h) ORDER BY occurred_at DESC,id),'[]') FROM (
 SELECT s.id,s.title,s.occurred_at,c.provider AS agent,s.metadata->'Session' AS session,s.metadata->'State' AS state,s.metadata->'Handoff' AS handoff
 FROM visible_sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship='agent_reported'
 WHERE s.kind='agent_handoff' AND x.entity=$2::uuid
 ORDER BY s.occurred_at DESC,s.id LIMIT 5)h),
 (SELECT coalesce(jsonb_agg(to_jsonb(d) ORDER BY occurred_at DESC,id),'[]') FROM (
 SELECT s.id,s.title,s.occurred_at,c.provider AS agent,s.metadata->'State' AS state,left(s.body,500) AS summary
 FROM visible_sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship='agent_reported'
 WHERE s.kind='agent_decision' AND x.entity=$2::uuid
 ORDER BY s.occurred_at DESC,s.id LIMIT 8)d),
 (SELECT coalesce(jsonb_agg(to_jsonb(s)),'[]') FROM (
 SELECT s.id,s.kind,s.title,left(s.body,500) AS excerpt,coalesce(s.metadata->>'State','') AS state,
 (SELECT coalesce(jsonb_agg(to_jsonb(item)),'[]') FROM (
 SELECT m.statement,d.resolution,d.owner_confirmed FROM memories m
 JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE (m.owner,m.source)=(s.owner,s.id)
 ORDER BY d.owner_confirmed DESC,m.fact_at DESC NULLS LAST,m.id LIMIT 8
 ) item) AS decisions
 FROM visible_sources s WHERE ($3='' OR s.search @@ websearch_to_tsquery('english',$3))
 ORDER BY s.occurred_at DESC,s.id LIMIT 15)s)`, owner, filter, query).Scan(&tasks, &memories, &handoffs, &decisions, &matches)
			if err == nil {
				var records []json.RawMessage
				switch view {
				case "tasks":
					result["tasks"] = tasks
					records = []json.RawMessage{tasks}
				case "search":
					result["matches"] = matches
					records = []json.RawMessage{matches}
				default:
					result["tasks"] = tasks
					result["memories"] = memories
					result["handoffs"] = handoffs
					result["decisions"] = decisions
					records = []json.RawMessage{tasks, memories, handoffs, decisions}
				}
				_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, agentReadEvent(agent, view, scope, filter, session, records...))
			}
			if err == nil {
				err = tx.Commit(ctx)
			}
			if err != nil {
				internal(w, err)
				return
			}
			encode(w, 200, result)
			return
		}
		var handoffs json.RawMessage
		err = tx.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(h) ORDER BY occurred_at DESC,id),'[]') FROM (
 SELECT s.id,s.title,s.occurred_at,c.provider AS agent,e.id AS project_id,e.name AS project,
 s.metadata->'Session' AS session,s.metadata->'State' AS state,s.metadata->'Handoff' AS handoff
 FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship='agent_reported'
 JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity) AND e.kind IN('project','repository')
 WHERE s.owner=$1 AND s.kind='agent_handoff' AND NOT s.suppressed
 AND NOT EXISTS(SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity) AND excluded.relationship='excluded')
 AND ($2='' OR e.id=nullif($2,'')::uuid)
 AND ($3='' OR s.search @@ websearch_to_tsquery('english',$3)) ORDER BY s.occurred_at DESC,s.id LIMIT 15)h`, owner, filter, query).Scan(&handoffs)
		result["handoffs"] = handoffs
		if err == nil && project == "" && query == "" && filter == "" {
			var projects json.RawMessage
			err = tx.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(p)),'[]') FROM (
 SELECT id,name,kind FROM entities WHERE owner=$1 AND kind IN('project','repository')
 ORDER BY name,id LIMIT 100 OFFSET $2)p`, owner, queryOffset(r)).Scan(&projects)
			result["projects"] = projects
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, agentReadEvent(agent, "handoffs", scope, filter, session, handoffs))
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			internal(w, err)
			return
		}
		encode(w, 200, result)
		return
	}
	var input struct {
		Kind    string `json:"kind,omitempty"`
		Session string `json:"session"`
		Project string `json:"project,omitempty"`
		agentHandoff
	}
	if !decode(w, r, &input) {
		return
	}
	input.Title, input.Summary, input.Session = strings.TrimSpace(input.Title), strings.TrimSpace(input.Summary), strings.TrimSpace(input.Session)
	body, err := json.Marshal(input.agentHandoff)
	if input.Kind != "" && input.Kind != "handoff" && input.Kind != "decision" || err != nil || input.Title == "" || len(input.Title) > 240 || input.Summary == "" || input.Session == "" || len(input.Session) > 120 || len(body) > 8000 ||
		len(input.Artifacts) > 20 || len(input.Tests) > 20 || strings.ContainsRune(input.Title+input.Summary+input.Session+input.Remaining+strings.Join(input.Artifacts, "")+strings.Join(input.Tests, ""), 0) ||
		input.Kind == "decision" && (len(input.Artifacts) > 0 || len(input.Tests) > 0 || input.Remaining != "") {
		fail(w, 400, "Provide a session, title, and concise handoff of up to 8,000 bytes")
		return
	}
	target := strings.ToLower(strings.TrimSpace(input.Project))
	if project == "" {
		if !uuidRE.MatchString(target) {
			fail(w, 400, "Choose a project ID from the workspace context for this handoff")
			return
		}
		project = target
	} else if target != "" && target != project {
		fail(w, 403, "This token is limited to its approved project")
		return
	}
	err = tx.QueryRow(ctx, `SELECT name FROM entities WHERE owner=$1 AND id=$2 AND kind IN('project','repository') FOR KEY SHARE`, owner, project).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Project not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	recordKind, recordState := "agent_handoff", "agent_reported"
	recordLabel := memoryAgentNames[agent] + " handoff (agent-reported)"
	if input.Kind == "decision" {
		recordKind, recordState = "agent_decision", "proposed"
		recordLabel = memoryAgentNames[agent] + " decision (proposed)"
	}
	metadata, _ := json.Marshal(map[string]any{"Role": "assistant", "State": recordState, "Session": input.Session, "Handoff": input.agentHandoff})
	hash := digest(body)
	var connection, id string
	_, err = tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,$2,$3,'paused') ON CONFLICT(owner,provider) DO NOTHING`, owner, agent, memoryAgentNames[agent])
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider=$2`, owner, agent).Scan(&connection)
	}
	remote := project + ":" + hash
	if recordKind == "agent_decision" {
		remote = project + ":decision:" + hash
	}
	created := false
	if err == nil {
		err = tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3,$8,$4,$5,'/?view=memory&source='||id,now(),$6,$7 FROM (SELECT gen_random_uuid() id) fresh
 ON CONFLICT(owner,connection,remote_id) DO NOTHING RETURNING id`, owner, connection, remote, input.Title,
			strings.Join([]string{recordLabel, input.Summary, input.Remaining, strings.Join(input.Artifacts, "\n"), strings.Join(input.Tests, "\n")}, "\n"), metadata, hash, recordKind).Scan(&id)
		created = err == nil
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3 AND NOT suppressed`, owner, connection, remote).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				fail(w, 409, "This handoff was removed from memory")
				return
			}
		}
	}
	if err == nil && created {
		_, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'agent_reported')`, owner, id, project)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, memoryAgentNames[agent]+" contributed "+recordKind+" "+id+" for "+project)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	encode(w, status, map[string]any{"id": id, "state": recordState, "created": created, "project_id": project})
}
