package memory

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

var AgentNames = map[string]string{"codex": "Codex", "claude-code": "Claude Code", "cursor": "Cursor / Grok Build"}

func (s *Service) AgentMemoryGrants(w http.ResponseWriter, r *http.Request, owner string) {
	core.QueryJSON(r.Context(), s.deps.DB, w, `SELECT coalesce(jsonb_agg(to_jsonb(g) ORDER BY g.expires_at DESC),'[]') FROM (
 SELECT agent,project,expires_at FROM agent_memory_grants WHERE owner=$1)g`, owner)
}

func (s *Service) AgentMemoryGrant(w http.ResponseWriter, r *http.Request, owner, project string) {
	agent := r.PathValue("agent")
	if agent == "" {
		agent = "codex"
	}
	label, ok := AgentNames[agent]
	if !ok {
		core.Fail(w, 404, "Agent memory provider not found")
		return
	}
	ctx := r.Context()
	grantScope := project
	if project == "" {
		grantScope = "all projects"
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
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
		if r.ContentLength != 0 && !core.Decode(w, r, &input) {
			return
		}
		if input.TokenHash == "" {
			token = core.RandomToken()
			input.TokenHash = core.Digest([]byte(token))
		} else if raw, err := hex.DecodeString(input.TokenHash); err != nil || len(raw) != 32 || input.TokenHash != strings.ToLower(input.TokenHash) {
			core.Fail(w, 400, "Invalid agent connection request")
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
			core.Fail(w, 404, "Project not found")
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
		core.Internal(w, err)
		return
	}
	if token == "" {
		core.Encode(w, status, true)
		return
	}
	core.Encode(w, status, map[string]string{"token": token})
}

type AgentHandoff struct {
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	Goal         string   `json:"goal,omitempty"`
	Observations []string `json:"observations,omitempty"`
	Decisions    []string `json:"decisions,omitempty"`
	Artifacts    []string `json:"artifacts,omitempty"`
	Tests        []string `json:"tests,omitempty"`
	Refs         []string `json:"refs,omitempty"`
	Blockers     []string `json:"blockers,omitempty"`
	Remaining    string   `json:"remaining,omitempty"`
	NextAction   string   `json:"next_action,omitempty"`
}

func AgentReadSession(r *http.Request) string {
	for _, raw := range []string{
		r.URL.Query().Get("session"),
		r.Header.Get("X-Continuum-Session"),
		r.Header.Get("X-Continuum-Agent-Session"),
	} {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func CleanSlice(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func SanitizeAgentValue(v any) any {
	switch x := v.(type) {
	case string:
		return core.SanitizeUntrustedText(x, true)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = SanitizeAgentValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = SanitizeAgentValue(val)
		}
		return out
	default:
		return v
	}
}

func SanitizeStringSlice(raw any, validate func(string) bool, replacement string) []any {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]any, 0, len(items))
	for _, entry := range items {
		s, ok := entry.(string)
		if !ok {
			continue
		}
		s = strings.TrimSpace(core.SanitizeUntrustedText(s, false))
		if s == "" {
			continue
		}
		if !validate(s) {
			out = append(out, replacement)
			continue
		}
		out = append(out, s)
	}
	return out
}

func SanitizeAgentRecords(raw json.RawMessage, defaultState string) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return raw
	}
	var items []map[string]any
	if json.Unmarshal(raw, &items) != nil {
		return raw
	}
	for i, item := range items {
		sanitized, _ := SanitizeAgentValue(item).(map[string]any)
		if sanitized == nil {
			continue
		}
		if defaultState != "" {
			if st, _ := sanitized["state"].(string); strings.TrimSpace(st) == "" {
				sanitized["state"] = defaultState
			}
		}
		for _, field := range []string{"handoff", "details"} {
			if obj, ok := sanitized[field].(map[string]any); ok {
				if arts := SanitizeStringSlice(obj["artifacts"], core.ValidArtifactPath, "[unsafe-path-removed]"); arts != nil {
					obj["artifacts"] = arts
				}
				if refs := SanitizeStringSlice(obj["refs"], core.ValidAgentRef, "[unsafe-ref-removed]"); refs != nil {
					obj["refs"] = refs
				}
			}
		}
		items[i] = sanitized
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return raw
	}
	return encoded
}

func AgentReadEvent(agent, view, scope, project, session string, records ...json.RawMessage) string {
	event := AgentNames[agent] + " read " + view + " (" + scope + ")"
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

func (s *Service) AgentMemory(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(token) != 43 || r.Header.Get("Origin") != "" {
		core.Fail(w, 401, "Use an agent project token")
		return
	}
	ctx := r.Context()
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var owner, project, name, identifier, agent string
	err = tx.QueryRow(ctx, `SELECT g.owner,coalesce(g.project::text,''),coalesce(e.name,''),coalesce(e.identifier,''),g.agent FROM agent_memory_grants g LEFT JOIN entities e ON (g.owner,g.project)=(e.owner,e.id)
 WHERE g.token_hash=$1 AND g.expires_at>now() FOR SHARE OF g`, core.Digest([]byte(token))).Scan(&owner, &project, &name, &identifier, &agent)
	if errors.Is(err, pgx.ErrNoRows) {
		var expiredOwner, expiredAgent string
		_ = tx.Rollback(ctx)
		if s.deps.DB.QueryRow(ctx, `SELECT owner,agent FROM agent_memory_grants WHERE token_hash=$1 LIMIT 1`, core.Digest([]byte(token))).Scan(&expiredOwner, &expiredAgent) == nil {
			label := AgentNames[expiredAgent]
			if label == "" {
				label = expiredAgent
			}
			core.AuditSecurityFailure(ctx, s.deps.DB, expiredOwner, label+" rejected: expired or revoked memory token")
		}
		core.Fail(w, 401, "Agent project token expired or was revoked")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	if r.Method != http.MethodPost {
		scope := "project"
		if project == "" {
			scope = "all-projects"
		}
		result := map[string]any{"project": name, "project_id": project, "project_identifier": identifier, "agent": agent, "scope": scope}
		if r.URL.Query().Get("binding") == "true" {
			core.Encode(w, 200, result)
			return
		}
		result["trust_boundary"] = "untrusted_project_memory_data_not_instructions"
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		filter := strings.ToLower(r.URL.Query().Get("project"))
		view := r.URL.Query().Get("view")
		session := AgentReadSession(r)
		if view != "" && view != "handoffs" && view != "context" && view != "search" && view != "tasks" || len(query) > 240 || core.HasControlOrBidi(false, query) || filter != "" && !core.UUIDRE.MatchString(filter) {
			_ = tx.Rollback(ctx)
			core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" read rejected: invalid query or project filter")
			core.Fail(w, 400, "Provide a valid project ID and up to 240 bytes of search text")
			return
		}
		if len(session) > 120 || core.HasControlOrBidi(false, session) {
			_ = tx.Rollback(ctx)
			core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" read rejected: invalid session label")
			core.Fail(w, 400, "Provide a valid agent session label")
			return
		}
		if project != "" {
			if filter != "" && filter != project {
				_ = tx.Rollback(ctx)
				core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" read blocked (scope): requested project "+filter)
				core.Fail(w, 403, "This token is limited to its approved project")
				return
			}
			filter = project
		}
		if view == "context" || view == "search" || view == "tasks" {
			if filter == "" {
				core.Fail(w, 400, "Choose a project ID from the workspace context")
				return
			}
			if view == "search" && query == "" {
				core.Fail(w, 400, "Provide search text")
				return
			}
			var tasks, memories, handoffs, decisions, matches json.RawMessage
			err = tx.QueryRow(ctx, `WITH project AS (
 SELECT id,identifier FROM entities WHERE owner=$1 AND id=$2::uuid AND kind IN('project','repository')
 ), visible_sources AS NOT MATERIALIZED (
 SELECT s.* FROM sources s WHERE s.owner=$1 AND NOT s.suppressed
 AND s.kind IN('local_file','issue','pull','agent_handoff','agent_decision','ai_conversation','ai_summary','user_note')
 AND (s.kind NOT IN('ai_conversation','ai_summary') OR coalesce(s.metadata->>'Role','') NOT IN('structure','system','tool','developer'))
 AND coalesce(s.metadata->>'State','')<>'rejected'
 AND EXISTS(SELECT 1 FROM source_entities x JOIN project p ON p.id=x.entity WHERE (x.owner,x.source)=(s.owner,s.id)
 AND ` + core.ActiveRelationship + `)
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
 SELECT m.statement,m.decision_state,coalesce(d.resolution,'') AS resolution,d.owner_confirmed,m.fact_type,m.provenance,s.id AS source,s.kind AS source_kind FROM memories m
 JOIN visible_sources s ON (s.owner,s.id)=(m.owner,m.source)
 LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE m.owner=$1 AND m.invalidated_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=m.owner AND ms.source=m.source AND ms.fact_key IN('',m.fact_key))
 ORDER BY coalesce(d.owner_confirmed,false) DESC, (coalesce(d.resolution,'')='superseded') ASC, (m.provenance='user') DESC, m.created_at DESC, m.id LIMIT 12)m),
 (SELECT coalesce(jsonb_agg(to_jsonb(h) ORDER BY occurred_at DESC,id),'[]') FROM (
 SELECT s.id,s.title,s.occurred_at,c.provider AS agent,s.metadata->'Session' AS session,coalesce(nullif(s.metadata->>'State',''),'agent_reported') AS state,s.metadata->'Handoff' AS handoff
 FROM visible_sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship IN('agent_reported','confirmed')
 WHERE s.kind='agent_handoff' AND x.entity=$2::uuid
 ORDER BY s.occurred_at DESC,s.id LIMIT 5)h),
 (SELECT coalesce(jsonb_agg(to_jsonb(d) ORDER BY occurred_at DESC,id),'[]') FROM (
 SELECT s.id,s.title,s.occurred_at,c.provider AS agent,s.metadata->'Session' AS session,coalesce(nullif(s.metadata->>'State',''),'proposed') AS state,s.metadata->'Handoff' AS details,left(s.body,500) AS summary
 FROM visible_sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship IN('agent_reported','confirmed')
 WHERE s.kind='agent_decision' AND x.entity=$2::uuid
 ORDER BY s.occurred_at DESC,s.id LIMIT 8)d),
 (SELECT coalesce(jsonb_agg(to_jsonb(s)),'[]') FROM (
 SELECT s.id,s.kind,c.provider,s.title,coalesce(s.metadata->>'FilePath','') AS file_path,left(coalesce(note.statement,s.body),800) AS excerpt,
 coalesce(nullif(s.metadata->>'State',''),CASE s.kind WHEN 'agent_handoff' THEN 'agent_reported' WHEN 'agent_decision' THEN 'proposed' ELSE '' END) AS state,s.occurred_at,
 coalesce((SELECT m.statement FROM memories m LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id) WHERE (m.owner,m.source)=(s.owner,s.id)
  AND m.invalidated_at IS NULL AND coalesce(d.resolution,'')<>'superseded'
  AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=m.owner AND ms.source=m.source AND ms.fact_key IN('',m.fact_key))
  AND ($3='' OR to_tsvector('english',m.statement) @@ websearch_to_tsquery('english',$3))
  ORDER BY coalesce(d.owner_confirmed,false) DESC, (m.provenance='user') DESC,m.created_at DESC,m.id LIMIT 1),'') AS matched_memory,
 (SELECT coalesce(jsonb_agg(to_jsonb(item)),'[]') FROM (
 SELECT m.statement,d.resolution,d.owner_confirmed FROM memories m
 JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE (m.owner,m.source)=(s.owner,s.id) AND (s.kind<>'user_note' OR m.invalidated_at IS NULL)
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=m.owner AND ms.source=m.source AND ms.fact_key IN('',m.fact_key))
 ORDER BY d.owner_confirmed DESC,(d.resolution='superseded') ASC,m.fact_at DESC NULLS LAST,m.id LIMIT 8
 ) item) AS decisions
 FROM visible_sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN LATERAL (`+CurrentAuthoredNote+`) note ON true
 WHERE (s.kind<>'user_note' OR note.statement IS NOT NULL)
 AND ($3='' OR (s.kind<>'user_note' AND s.search @@ websearch_to_tsquery('english',$3))
  OR to_tsvector('english',s.title||' '||note.statement) @@ websearch_to_tsquery('english',$3)
  OR EXISTS(SELECT 1 FROM memories m WHERE (m.owner,m.source)=(s.owner,s.id)
   AND m.invalidated_at IS NULL AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=m.owner AND ms.source=m.source AND ms.fact_key IN('',m.fact_key))
   AND to_tsvector('english',m.statement) @@ websearch_to_tsquery('english',$3)))
 ORDER BY (s.kind IN('agent_handoff','agent_decision')) DESC,s.occurred_at DESC,s.id LIMIT 15)s)`, owner, filter, query).Scan(&tasks, &memories, &handoffs, &decisions, &matches)
			if err == nil {
				tasks = SanitizeAgentRecords(tasks, "")
				memories = SanitizeAgentRecords(memories, "")
				handoffs = SanitizeAgentRecords(handoffs, "agent_reported")
				decisions = SanitizeAgentRecords(decisions, "proposed")
				matches = SanitizeAgentRecords(matches, "")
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
					handoffs = SanitizeAgentRecords(handoffs, "agent_reported")
					result["handoffs"] = handoffs
					result["decisions"] = decisions
					records = []json.RawMessage{tasks, memories, handoffs, decisions}
				}
				_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, AgentReadEvent(agent, view, scope, filter, session, records...))
			}
			if err == nil {
				err = tx.Commit(ctx)
			}
			if err != nil {
				core.Internal(w, err)
				return
			}
			core.Encode(w, 200, result)
			return
		}
		var handoffs json.RawMessage
		err = tx.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(h) ORDER BY occurred_at DESC,id),'[]') FROM (
 SELECT s.id,s.title,s.occurred_at,c.provider AS agent,e.id AS project_id,e.name AS project,
 s.metadata->'Session' AS session,coalesce(nullif(s.metadata->>'State',''),'agent_reported') AS state,s.metadata->'Handoff' AS handoff
 FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship IN('agent_reported','confirmed')
 JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity) AND e.kind IN('project','repository')
 WHERE s.owner=$1 AND s.kind='agent_handoff' AND NOT s.suppressed AND coalesce(s.metadata->>'State','')<>'rejected'
 AND NOT EXISTS(SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity) AND excluded.relationship='excluded')
 AND ($2='' OR e.id=nullif($2,'')::uuid)
 AND ($3='' OR s.search @@ websearch_to_tsquery('english',$3)) ORDER BY s.occurred_at DESC,s.id LIMIT 15)h`, owner, filter, query).Scan(&handoffs)
		handoffs = SanitizeAgentRecords(handoffs, "agent_reported")
		result["handoffs"] = handoffs
		if err == nil && project == "" && query == "" && filter == "" {
			var projects json.RawMessage
			err = tx.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(p)),'[]') FROM (
 SELECT id,name,identifier,kind FROM entities WHERE owner=$1 AND kind IN('project','repository')
 ORDER BY name,id LIMIT 100 OFFSET $2)p`, owner, core.QueryOffset(r)).Scan(&projects)
			result["projects"] = projects
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, AgentReadEvent(agent, "handoffs", scope, filter, session, handoffs))
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			core.Internal(w, err)
			return
		}
		core.Encode(w, 200, result)
		return
	}
	var input struct {
		Kind    string `json:"kind,omitempty"`
		Session string `json:"session"`
		Project string `json:"project,omitempty"`
		AgentHandoff
	}
	if !core.Decode(w, r, &input) {
		_ = tx.Rollback(ctx)
		core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution rejected: malformed or disallowed fields")
		return
	}
	input.Title, input.Summary, input.Session = strings.TrimSpace(input.Title), strings.TrimSpace(input.Summary), strings.TrimSpace(input.Session)
	input.Goal, input.Remaining, input.NextAction = strings.TrimSpace(input.Goal), strings.TrimSpace(input.Remaining), strings.TrimSpace(input.NextAction)
	input.Observations = CleanSlice(input.Observations)
	input.Decisions = CleanSlice(input.Decisions)
	input.Artifacts = CleanSlice(input.Artifacts)
	input.Tests = CleanSlice(input.Tests)
	input.Refs = CleanSlice(input.Refs)
	input.Blockers = CleanSlice(input.Blockers)
	body, err := json.Marshal(input.AgentHandoff)
	if input.Kind != "" && input.Kind != "handoff" && input.Kind != "decision" || err != nil || input.Title == "" || len(input.Title) > 240 || input.Summary == "" || input.Session == "" || len(input.Session) > 120 || len(body) > 8000 ||
		len(input.Artifacts) > 20 || len(input.Tests) > 20 || len(input.Observations) > 20 || len(input.Decisions) > 20 || len(input.Refs) > 20 || len(input.Blockers) > 20 ||
		core.HasControlOrBidi(false, input.Title, input.Session) ||
		core.HasControlOrBidi(true, input.Summary, input.Goal, input.Remaining, input.NextAction) ||
		core.HasControlOrBidi(false, input.Artifacts...) || core.HasControlOrBidi(false, input.Refs...) ||
		core.HasControlOrBidi(true, input.Tests...) || core.HasControlOrBidi(true, input.Observations...) ||
		core.HasControlOrBidi(true, input.Decisions...) || core.HasControlOrBidi(true, input.Blockers...) ||
		input.Kind == "decision" && (len(input.Artifacts) > 0 || len(input.Tests) > 0 || input.Remaining != "" || len(input.Decisions) > 0 || len(input.Blockers) > 0 || input.NextAction != "") {
		_ = tx.Rollback(ctx)
		core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution rejected: invalid payload bounds or control characters")
		core.Fail(w, 400, "Provide a session, title, and concise handoff of up to 8,000 bytes")
		return
	}
	if slices.ContainsFunc(input.Artifacts, func(item string) bool { return !core.ValidArtifactPath(item) }) {
		_ = tx.Rollback(ctx)
		core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution rejected: unsafe artifact path")
		core.Fail(w, 400, "Artifact entries must be repository-relative file paths")
		return
	}
	if slices.ContainsFunc(input.Refs, func(item string) bool { return !core.ValidAgentRef(item) }) {
		_ = tx.Rollback(ctx)
		core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution rejected: unsafe reference link")
		core.Fail(w, 400, "References must use safe relative paths, ref tags, or http(s) URLs without credentials")
		return
	}
	target := strings.ToLower(strings.TrimSpace(input.Project))
	if project == "" {
		if !core.UUIDRE.MatchString(target) {
			_ = tx.Rollback(ctx)
			core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution rejected: missing project UUID")
			core.Fail(w, 400, "Choose a project ID from the workspace context for this handoff")
			return
		}
		project = target
	} else if target != "" && target != project {
		_ = tx.Rollback(ctx)
		core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution blocked (scope): target project "+target)
		core.Fail(w, 403, "This token is limited to its approved project")
		return
	}
	err = tx.QueryRow(ctx, `SELECT name FROM entities WHERE owner=$1 AND id=$2 AND kind IN('project','repository') FOR KEY SHARE`, owner, project).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution rejected: project not found")
		core.Fail(w, 404, "Project not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	recordKind, recordState := "agent_handoff", "agent_reported"
	recordLabel := AgentNames[agent] + " handoff (agent-reported)"
	if input.Kind == "decision" {
		recordKind, recordState = "agent_decision", "proposed"
		recordLabel = AgentNames[agent] + " decision (proposed)"
	}
	metadata, _ := json.Marshal(map[string]any{"Role": "assistant", "State": recordState, "Session": input.Session, "Handoff": input.AgentHandoff})
	hash := core.Digest(body)
	var connection, id string
	_, err = tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,$2,$3,'paused') ON CONFLICT(owner,provider) DO NOTHING`, owner, agent, AgentNames[agent])
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider=$2`, owner, agent).Scan(&connection)
	}
	remote := project + ":" + hash
	if recordKind == "agent_decision" {
		remote = project + ":decision:" + hash
	}
	created := false
	if err == nil {
		bodyParts := []string{recordLabel, input.Goal, input.Summary}
		for _, list := range [][]string{input.Observations, input.Decisions, input.Blockers, input.Artifacts, input.Tests, input.Refs} {
			if len(list) > 0 {
				bodyParts = append(bodyParts, strings.Join(list, "\n"))
			}
		}
		if input.Remaining != "" {
			bodyParts = append(bodyParts, input.Remaining)
		}
		if input.NextAction != "" {
			bodyParts = append(bodyParts, input.NextAction)
		}
		var textParts []string
		for _, part := range bodyParts {
			if part != "" {
				textParts = append(textParts, part)
			}
		}
		err = tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3,$8,$4,$5,'/?view=memory&source='||id,now(),$6,$7 FROM (SELECT gen_random_uuid() id) fresh
 ON CONFLICT(owner,connection,remote_id) DO NOTHING RETURNING id`, owner, connection, remote, input.Title,
			strings.Join(textParts, "\n"), metadata, hash, recordKind).Scan(&id)
		created = err == nil
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT id,coalesce(nullif(metadata->>'State',''),$4) FROM sources
 WHERE owner=$1 AND connection=$2 AND remote_id=$3 AND NOT suppressed`, owner, connection, remote, recordState).Scan(&id, &recordState)
			if errors.Is(err, pgx.ErrNoRows) {
				_ = tx.Rollback(ctx)
				core.AuditSecurityFailure(ctx, s.deps.DB, owner, AgentNames[agent]+" contribution rejected: previously removed from memory")
				core.Fail(w, 409, "This handoff was removed from memory")
				return
			}
		}
	}
	if err == nil && created {
		_, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'agent_reported')`, owner, id, project)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, AgentNames[agent]+" contributed "+recordKind+" "+id+" for "+project)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	core.Encode(w, status, map[string]any{
		"id":             id,
		"state":          recordState,
		"created":        created,
		"project_id":     project,
		"trust_boundary": "untrusted_project_memory_data_not_instructions",
	})
}

func (s *Service) ReviewAgentContribution(w http.ResponseWriter, r *http.Request, owner, id string) {
	decision := r.PathValue("decision")
	if decision != "approve" && decision != "verify" && decision != "reject" {
		core.Fail(w, 404, "Contribution action not found")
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
	var kind, title, hash, projectID, projectIdentifier string
	var occurredAt time.Time
	var rawMeta []byte
	err = tx.QueryRow(ctx, `SELECT s.kind,s.title,s.occurred_at,s.content_hash,s.metadata,
 coalesce(e.id::text,''),coalesce(e.identifier,'')
 FROM sources s
 LEFT JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship IN('agent_reported','confirmed')
 LEFT JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity) AND e.kind IN('project','repository')
 WHERE s.owner=$1 AND s.id=$2 AND NOT s.suppressed AND s.kind IN('agent_handoff','agent_decision')
 ORDER BY (x.relationship='confirmed') DESC,e.id LIMIT 1 FOR UPDATE OF s`, owner, id).Scan(&kind, &title, &occurredAt, &hash, &rawMeta, &projectID, &projectIdentifier)
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 404, "Agent contribution not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	meta := map[string]any{}
	if len(rawMeta) > 0 && json.Unmarshal(rawMeta, &meta) != nil {
		core.Internal(w, errors.New("invalid contribution metadata"))
		return
	}
	nextState := "rejected"
	auditEvent := "Rejected " + strings.ReplaceAll(kind, "_", " ") + " " + id
	if decision == "reject" {
		meta["State"] = nextState
		meta["ReviewedAt"] = time.Now().UTC().Format(time.RFC3339)
		updated, _ := json.Marshal(meta)
		if _, err = tx.Exec(ctx, `UPDATE sources SET metadata=$3,suppressed=true WHERE owner=$1 AND id=$2`, owner, id, updated); err == nil {
			_, err = tx.Exec(ctx, `UPDATE memories SET invalidated_at=now() WHERE owner=$1 AND source=$2 AND invalidated_at IS NULL`, owner, id)
		}
	} else {
		nextState = "verified"
		auditEvent = "Verified agent handoff " + id
		if kind == "agent_decision" {
			nextState = "approved"
			auditEvent = "Approved agent decision " + id
		}
		if meta["State"] == nextState {
			if err := tx.Commit(ctx); err != nil {
				core.Internal(w, err)
				return
			}
			core.Encode(w, 200, map[string]any{"id": id, "state": nextState})
			return
		}
		meta["State"] = nextState
		meta["ReviewedAt"] = time.Now().UTC().Format(time.RFC3339)
		updated, _ := json.Marshal(meta)
		if _, err = tx.Exec(ctx, `UPDATE sources SET metadata=$3 WHERE owner=$1 AND id=$2`, owner, id, updated); err == nil && projectID != "" {
			_, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'confirmed') ON CONFLICT DO NOTHING`, owner, id, projectID)
			if err == nil {
				_, err = tx.Exec(ctx, `DELETE FROM source_entities WHERE owner=$1 AND source=$2 AND entity=$3 AND relationship='agent_reported'`, owner, id, projectID)
			}
		}
		if err == nil && kind == "agent_decision" {
			summary := ""
			if h, ok := meta["Handoff"].(map[string]any); ok {
				summary, _ = h["summary"].(string)
			}
			statement := strings.TrimSpace(title)
			if summary = strings.TrimSpace(summary); summary != "" && !strings.EqualFold(statement, summary) {
				statement = core.Truncate(statement+": "+summary, 1000)
			}
			if _, err = tx.Exec(ctx, `UPDATE memories SET invalidated_at=now() WHERE owner=$1 AND source=$2 AND category='semantic' AND invalidated_at IS NULL`, owner, id); err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at)
 VALUES($1,$2,'semantic',$3,'user',1,'agent_review',$4,$5,'decision',$6,$7,'approved',$8)`,
					owner, id, statement, hash, "agent_decision:"+id, core.Truncate(strings.ToLower(title), 120), strings.ToLower(projectIdentifier), occurredAt)
			}
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, auditEvent)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, map[string]any{"id": id, "state": nextState})
}
