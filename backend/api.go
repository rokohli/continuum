package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/argon2"
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

func (a *app) routes() http.Handler {
	router := http.NewServeMux()
	liveHandler := func(w http.ResponseWriter, r *http.Request) {
		payload := map[string]any{"ok": true, "revision": a.revision()}
		if bt := a.buildTimestamp(); bt != "" {
			payload["build_time"] = bt
		}
		encode(w, 200, payload)
	}
	readyHandler := func(w http.ResponseWriter, r *http.Request) {
		if a.db == nil || a.db.Ping(r.Context()) != nil {
			fail(w, 503, "Database unavailable")
			return
		}
		payload := map[string]any{"ok": true, "revision": a.revision()}
		if bt := a.buildTimestamp(); bt != "" {
			payload["build_time"] = bt
		}
		var schema string
		if err := a.db.QueryRow(r.Context(), "SELECT coalesce(max(version), '') FROM schema_migrations").Scan(&schema); err == nil && schema != "" {
			payload["schema"] = schema
		}
		encode(w, 200, payload)
	}
	router.HandleFunc("GET /health/live", liveHandler)
	router.HandleFunc("GET /health/ready", readyHandler)
	router.HandleFunc("GET /api/health/live", liveHandler)
	router.HandleFunc("GET /api/health/ready", readyHandler)
	var mu sync.Mutex
	count, reset := 0, time.Now()
	limit := authRateLimit()
	router.HandleFunc("POST /api/auth/{mode}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if time.Since(reset) > time.Minute {
			count = 0
			reset = time.Now()
		}
		count++
		allowed := count <= limit
		mu.Unlock()
		if !allowed {
			fail(w, 429, "Try again in a minute")
			return
		}
		a.signIn(w, r)
	})
	router.HandleFunc("GET /api/oauth/{provider}/callback", a.protected(a.oauthCallback))
	router.HandleFunc("GET /api/agent-memory", a.agentMemory)
	router.HandleFunc("POST /api/agent-memory", a.agentMemory)
	handlers := map[string]http.HandlerFunc{
		"GET /api/me": a.me, "POST /api/me/logout": a.logout, "DELETE /api/me": a.deleteAccount,
		"GET /api/overview": a.overview, "POST /api/demo": a.demo,
		"GET /api/tasks": a.tasks, "POST /api/tasks": a.createTask, "PATCH /api/tasks/{id}": a.updateTask,
		"GET /api/tasks/{id}": a.taskDetail, "PUT /api/tasks/{id}/dependencies": a.setDependencies,
		"GET /api/memory": a.memoryList, "POST /api/memory/search": a.search, "POST /api/assistant/turn": a.homeTurn,
		"GET /api/assistant/threads": a.assistantThreads, "POST /api/assistant/threads": a.createAssistantThread,
		"PATCH /api/assistant/threads/{id}": a.renameAssistantThread, "DELETE /api/assistant/threads/{id}": a.deleteAssistantThread,
		"GET /api/assistant/turns": a.homeTurns, "DELETE /api/assistant/turns": a.clearHomeTurns,
		"POST /api/assistant/turns/{turn}/promote": a.promoteHomeTurn,
		"POST /api/memory": a.createPreference, "PATCH /api/memory/{id}": a.correctMemory,
		"GET /api/memory/{id}/resolution": a.decisionResolution, "POST /api/memory/{id}/resolution": a.decisionResolution,
		"DELETE /api/memory/{id}/resolution": a.decisionResolution,
		"DELETE /api/memory/{id}":            a.deleteMemory, "DELETE /api/sources/{id}": a.deleteSource, "GET /api/sources/{id}": a.sourceDetail,
		"GET /api/sources/{id}/note": a.sourceNote,
		"GET /api/entities":          a.entities, "GET /api/entities/{id}/related": a.entityRelated,
		"GET /api/imports": a.importList, "POST /api/imports": a.importPreview,
		"GET /api/imports/{id}": a.importDetail, "POST /api/imports/{id}/{action}": a.importControl,
		"GET /api/imports/{id}/memories":     a.importMemories,
		"GET /api/import-conversations/{id}": a.importedConversation,
		"GET /api/projects":                  a.importProjects, "GET /api/projects/{id}": a.projectTimeline,
		"GET /api/projects/{id}/export":  a.projectExport,
		"GET /api/agent-grants":          a.agentMemoryGrants,
		"POST /api/agent-grants/{agent}": a.agentMemoryGrant, "DELETE /api/agent-grants/{agent}": a.agentMemoryGrant,
		"POST /api/projects/{id}/agent-grants/{agent}": a.agentMemoryGrant, "DELETE /api/projects/{id}/agent-grants/{agent}": a.agentMemoryGrant,
		"POST /api/projects/{id}/codex-grant": a.agentMemoryGrant, "DELETE /api/projects/{id}/codex-grant": a.agentMemoryGrant,
		"GET /api/agent-contributions":                  a.agentContributions,
		"POST /api/agent-contributions/{id}/{decision}": a.reviewAgentContribution,
		"PATCH /api/sources/{id}/project":               a.correctImportProject,
		"GET /api/connections/files/folders":            a.fileFolders,
		"GET /api/connections/files/host-state":         a.hostFileState,
		"POST /api/connections/files/host-sync":         a.hostSyncFiles,
		"POST /api/connections/files/connect":           a.connectFiles,
		"POST /api/connections/files/pause":             a.controlFiles,
		"POST /api/connections/files/reindex":           a.controlFiles,
		"GET /api/connections/files/indexed":            a.indexedFiles,
		"PUT /api/connections/files/permissions":        a.filePermissions,
		"GET /api/connections/files/document":           a.fileRead,
		"GET /api/connections":                          a.connections, "POST /api/connections/{provider}/start": a.oauthStart,
		"GET /api/connections/{id}/options": a.connectionOptions, "PATCH /api/connections/{id}": a.configureConnection,
		"POST /api/connections/{id}/sync": a.syncNow, "POST /api/connections/{id}/cancel-sync": a.cancelSync, "DELETE /api/connections/{id}": a.disconnect,
		"GET /api/runs": a.runs, "GET /api/runs/{id}": a.runDetail, "POST /api/runs": a.planRun,
		"POST /api/runs/{id}/{decision}": a.decide,
		"GET /api/workflows":             a.workflows, "POST /api/workflows": a.prepareWorkflow,
		"GET /api/workflows/focus": a.workflowFocus,
		"GET /api/workflows/{id}":  a.workflowDetail, "POST /api/workflows/{id}/{decision}": a.decideWorkflow,
		"GET /api/proactive/settings": a.proactiveSettings, "PUT /api/proactive/settings": a.proactiveSettings,
		"GET /api/proactive/briefing": a.proactiveBriefing, "GET /api/proactive/metrics": a.proactiveMetrics,
		"GET /api/proactive/feedback":          a.proactiveFeedbackHistory,
		"GET /api/proactive/priority-preview":  a.observationPriorityPreview,
		"POST /api/proactive/suggestions/{id}": a.proactiveFeedback,
		"GET /api/settings":                    a.settings, "PATCH /api/settings": a.saveSettings, "PUT /api/settings/approval": a.setApprovalPolicy,
		"GET /api/computer-use/policy":         a.computerUsePolicyHandler, "PUT /api/computer-use/policy": a.computerUsePolicyHandler,
		"POST /api/computer-use/stop":          a.computerUseStop,
		"GET /api/computer-use/hosts":          a.computerUseHosts, "POST /api/computer-use/hosts": a.computerUseHosts,
		"DELETE /api/computer-use/hosts/{id}":  a.computerUseRevokeHost,
		"POST /api/computer-use/evaluate":      a.computerUseEvaluate,
		"GET /api/audit":                       a.auditLog, "GET /api/diagnostics": a.diagnostics, "GET /api/diagnostics/bundle": a.diagnosticsBundle, "GET /api/coding": a.codingInfo,
	}
	for pattern, handler := range handlers {
		router.HandleFunc(pattern, a.protected(handler))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		origin := r.Header.Get("Origin")
		if r.Method != "GET" && r.Method != "HEAD" && origin != a.origin && origin != a.apiOrigin &&
			!(r.Method == "POST" && r.URL.Path == "/api/agent-memory" && origin == "") {
			fail(w, 403, "Invalid request origin")
			return
		}
		router.ServeHTTP(w, r)
	})
}

func authRateLimit() int {
	const defaultLimit = 12
	if os.Getenv("CONTINUUM_TEST_MODE") != "1" {
		return defaultLimit
	}
	raw := strings.TrimSpace(os.Getenv("CONTINUUM_AUTH_RATE_LIMIT"))
	if raw == "" {
		return defaultLimit
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < defaultLimit {
		return defaultLimit
	}
	if n > 500 {
		return 500
	}
	return n
}

func sessionHash(r *http.Request) string {
	cookie, err := r.Cookie("continuum_session")
	if err != nil || len(cookie.Value) != 43 {
		return ""
	}
	return digest([]byte(cookie.Value))
}

func (a *app) protected(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var owner string
		err := a.db.QueryRow(r.Context(), "SELECT owner::text FROM sessions WHERE token_hash=$1 AND expires_at>now()", sessionHash(r)).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, 401, "Sign in to continue")
			return
		}
		if err != nil {
			internal(w, err)
			return
		}
		if id := r.PathValue("id"); id != "" && !uuidRE.MatchString(id) {
			fail(w, 404, "Record not found")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ownerContext{}, owner)))
	}
}

func passwordHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
}
func (a *app) cookie(w http.ResponseWriter, token string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "continuum_session", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(a.origin, "https://"), MaxAge: age})
}

func (a *app) signIn(w http.ResponseWriter, r *http.Request) {
	var input struct{ Email, Password string }
	if !decode(w, r, &input) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(input.Email))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 || len(input.Password) > 256 || len(input.Password) < 12 {
		fail(w, 400, "Enter a valid email and a password of 12–256 bytes")
		return
	}
	ctx := r.Context()
	var owner, stored string
	switch r.PathValue("mode") {
	case "register":
		salt := randBytes(16)
		hash := fmt.Sprintf("%x%x", salt, passwordHash(input.Password, salt))
		err = a.db.QueryRow(ctx, "INSERT INTO users(email,password) VALUES($1,$2) ON CONFLICT DO NOTHING RETURNING id", email, hash).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			fail(w, 409, "Account already exists")
			return
		}
	case "login":
		err = a.db.QueryRow(ctx, "SELECT id,password FROM users WHERE email=$1", email).Scan(&owner, &stored)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			internal(w, err)
			return
		}
		salt, hash := make([]byte, 16), make([]byte, 32)
		if raw, decodeErr := hex.DecodeString(stored); decodeErr == nil && len(raw) == 48 {
			salt, hash = raw[:16], raw[16:]
		}
		if subtle.ConstantTimeCompare(hash, passwordHash(input.Password, salt)) != 1 || owner == "" {
			fail(w, 401, "Email or password is incorrect")
			return
		}
		err = nil
	default:
		fail(w, 404, "Unknown authentication route")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	token := randomToken()
	if _, err := a.db.Exec(ctx, "INSERT INTO sessions VALUES($1,$2,now()+interval '7 days')", digest([]byte(token)), owner); err != nil {
		internal(w, err)
		return
	}
	a.cookie(w, token, 7*86400)
	encode(w, 200, map[string]string{"id": owner, "email": email})
}

func (a *app) me(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT jsonb_build_object('id',id,'email',email) FROM users WHERE id=$1`, uid(r))
}
func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if _, err := a.db.Exec(r.Context(), "DELETE FROM sessions WHERE token_hash=$1", sessionHash(r)); err != nil {
		internal(w, err)
		return
	}
	a.cookie(w, "", -1)
	encode(w, 200, true)
}
func (a *app) deleteAccount(w http.ResponseWriter, r *http.Request) {
	var input struct{ Confirmation string }
	if !decode(w, r, &input) {
		return
	}
	if input.Confirmation != "DELETE" {
		fail(w, 400, "Type DELETE to confirm")
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, uid(r)); err != nil {
		internal(w, err)
		return
	}
	tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id=$1 AND NOT EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND state='executing')`, uid(r))
	if err != nil {
		internal(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, 409, "An agent run is executing")
		return
	}
	if err = tx.Commit(ctx); err != nil {
		internal(w, err)
		return
	}
	a.cookie(w, "", -1)
	encode(w, 200, true)
}

const unqualifiedMailSuggestion = `(origin='gmail' AND status='suggested' AND NOT mail_actionable)`

func (a *app) overview(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT jsonb_build_object(
 'open',(SELECT count(*) FROM tasks WHERE owner=$1 AND status IN('open','suggested','in_progress','awaiting_review','blocked') AND NOT `+unqualifiedMailSuggestion+`),
 'waiting',(SELECT count(*) FROM tasks WHERE owner=$1 AND status='waiting'),
 'approval',(SELECT count(*) FROM runs WHERE owner=$1 AND workflow IS NULL AND state='approval' AND execute_until>now())+
 (SELECT count(*) FROM workflows WHERE owner=$1 AND approved_at IS NULL AND cancelled_at IS NULL AND expires_at>now()),
 'done',(SELECT count(*) FROM tasks WHERE owner=$1 AND status='completed'),
 'demo',EXISTS(SELECT 1 FROM connections WHERE owner=$1 AND provider='demo' AND status='connected'),
 'hasSources',EXISTS(SELECT 1 FROM connections WHERE owner=$1 AND provider IN('gmail','calendar','github','files','chatgpt','claude')
 AND status IN('connected','paused','import')))`, uid(r))
}

const tasksJSON = `SELECT coalesce(jsonb_agg(to_jsonb(t)-'owner'-'dedup_key'-'mail_actionable'),'[]') FROM (
 SELECT tasks.*,concise_activity_title(title) AS activity_title FROM tasks
 WHERE owner=$1 AND (CASE WHEN $9 THEN status IN('completed','dismissed') OR (origin='gmail' AND status='historical_candidate')
 WHEN $2='' THEN status<>'historical_candidate' ELSE status=$2 END) AND ($3='' OR origin=$3)
 AND NOT ` + unqualifiedMailSuggestion + `
 AND ($4='' OR project=$4) AND ($5='' OR kind=$5) AND ($6=0 OR priority=$6)
 AND (NOT $7::boolean OR due_at BETWEEN now() AND now()+interval '7 days')
 ORDER BY CASE WHEN $9 THEN updated_at END DESC,priority, due_at NULLS LAST, updated_at DESC,id LIMIT 50 OFFSET $8
 ) t`

func (a *app) tasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var offset, priority int
	_, _ = fmt.Sscan(q.Get("offset"), &offset)
	_, _ = fmt.Sscan(q.Get("priority"), &priority)
	a.query(w, r, tasksJSON, uid(r), q.Get("status"), q.Get("origin"), q.Get("project"), q.Get("kind"), priority, q.Get("soon") == "true", max(0, offset), q.Get("activity") == "history")
}

type taskInput struct {
	Title, Description, Project, Kind, Status string
	Priority                                  int
	DueAt                                     *time.Time
}

func validTask(input taskInput) bool {
	return len(strings.TrimSpace(input.Title)) > 0 && len(input.Title) <= 240 && len(input.Description) <= 12000 && len(input.Project) <= 160 && input.Priority >= 1 && input.Priority <= 3 && validKind(input.Kind)
}
func validKind(k string) bool {
	return strings.Contains("|general|communication|scheduling|coding|review|triage|", "|"+k+"|") && k != "" && !strings.Contains(k, "|")
}
func validStatus(s string) bool {
	switch s {
	case "suggested", "open", "waiting", "in_progress", "awaiting_review", "blocked", "completed", "dismissed":
		return true
	}
	return false
}

func (a *app) createTask(w http.ResponseWriter, r *http.Request) {
	var p taskInput
	if !decode(w, r, &p) {
		return
	}
	if p.Kind == "" {
		p.Kind = classifyTask(p.Title + " " + p.Description)
	}
	if p.Priority == 0 {
		p.Priority = 2
	}
	if !validTask(p) {
		fail(w, 400, "Invalid task fields")
		return
	}
	a.query(w, r, `WITH t AS(INSERT INTO tasks(owner,title,description,project,kind,priority,due_at) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING *),
 event AS(INSERT INTO task_events(owner,task,status,reason) SELECT owner,id,status,'Created by user' FROM t)
 SELECT to_jsonb(t)-'owner'-'mail_actionable' FROM t`, uid(r), strings.TrimSpace(p.Title), p.Description, p.Project, p.Kind, p.Priority, p.DueAt)
}
func (a *app) updateTask(w http.ResponseWriter, r *http.Request) {
	var p taskInput
	if !decode(w, r, &p) {
		return
	}
	statusOnly := p.Title == ""
	if (p.Status != "" && !validStatus(p.Status)) ||
		(statusOnly && (p.Status == "" || p.Kind != "" || p.Description != "" || p.Project != "" || p.Priority != 0 || p.DueAt != nil)) ||
		(!statusOnly && !validTask(p)) {
		fail(w, 400, "Invalid task fields")
		return
	}
	a.query(w, r, `WITH old AS(SELECT id,status,title AS prior_title FROM tasks WHERE owner=$1 AND id=$2 AND (status<>'historical_candidate' OR $3 IN('','open','dismissed')) FOR UPDATE),
 t AS(UPDATE tasks SET status=coalesce(nullif($3,''),tasks.status), title=coalesce(nullif($4,''),title),
 description=CASE WHEN $4='' THEN description ELSE $5 END, project=CASE WHEN $4='' THEN project ELSE $6 END,
 kind=coalesce(nullif($7,''),kind),priority=coalesce(nullif($8,0),priority),due_at=CASE WHEN $4='' THEN due_at ELSE $9 END,updated_at=now() 
 FROM old WHERE tasks.id=old.id RETURNING tasks.*, old.status AS prior, old.prior_title<>tasks.title AS title_changed),
 event AS(INSERT INTO task_events(owner,task,status,reason) SELECT owner,id,status,'Updated by user' FROM t WHERE prior<>status),
 title_edit AS(INSERT INTO task_events(owner,task,status,reason) SELECT owner,id,status,'Task title edited by owner' FROM t WHERE title_changed)
 SELECT to_jsonb(t)-'owner'-'prior'-'title_changed'-'mail_actionable' FROM t`, uid(r), sqlID(r), p.Status, p.Title, p.Description, p.Project, p.Kind, p.Priority, p.DueAt)
}
func (a *app) taskDetail(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT to_jsonb(t)-'owner'-'dedup_key'-'mail_actionable'||jsonb_build_object(
 'dependencies',coalesce((SELECT jsonb_agg(jsonb_build_object('id',dep.id,'title',dep.title,'status',dep.status))
 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency) WHERE d.owner=t.owner AND d.task=t.id),'[]'),
 'evidence',coalesce((SELECT jsonb_agg(jsonb_build_object('id',s.id,'title',s.title,'url',s.url,'kind',s.kind,'body',s.body,'occurred_at',s.occurred_at))
 FROM task_evidence e JOIN sources s ON (s.owner,s.id)=(e.owner,e.source) WHERE e.owner=t.owner AND e.task=t.id AND NOT s.suppressed),'[]'),
 'review_evidence',coalesce((SELECT jsonb_agg(to_jsonb(ev)) FROM (
 SELECT s.id,s.title,left(s.body,1100) AS body,s.url,s.kind,s.occurred_at FROM sources s
 WHERE t.status='historical_candidate' AND s.owner=t.owner AND NOT s.suppressed
 AND s.occurred_at>(SELECT min(prior.occurred_at) FROM task_evidence pe JOIN sources prior ON (prior.owner,prior.id)=(pe.owner,pe.source)
   WHERE (pe.owner,pe.task)=(t.owner,t.id) AND NOT prior.suppressed AND prior.metadata->>'Created' IS NOT NULL)
 AND (s.kind NOT IN('ai_conversation','ai_summary') OR (s.metadata->>'Created' IS NOT NULL AND NOT coalesce((s.metadata->>'ExcludedBranch')::boolean,false)))
 AND (s.search @@ plainto_tsquery('english',t.title) OR (t.project<>'' AND EXISTS(
  SELECT 1 FROM source_entities x JOIN entities p ON (p.owner,p.id)=(x.owner,x.entity)
  WHERE (x.owner,x.source)=(s.owner,s.id) AND `+activeRelationship+` AND p.identifier=lower(t.project))))
 AND NOT EXISTS(SELECT 1 FROM task_evidence e WHERE (e.owner,e.task,e.source)=(t.owner,t.id,s.id))
 ORDER BY (s.search @@ plainto_tsquery('english',t.title)) DESC,s.occurred_at DESC LIMIT 5)ev),'[]'),
 'related',coalesce((SELECT jsonb_agg(to_jsonb(rel)) FROM
 (SELECT other.id,other.title,other.status,other.origin FROM tasks other WHERE other.owner=t.owner AND other.id<>t.id
 AND (lower(other.title)=lower(t.title) OR (t.project<>'' AND lower(other.project)=lower(t.project)))
 ORDER BY other.updated_at DESC LIMIT 8)rel WHERE t.origin='import'),'[]'),
 'workflows',coalesce((SELECT jsonb_agg(jsonb_build_object('id',w.id,'goal',w.goal,'state',v.state) ORDER BY w.created_at DESC)
 FROM workflows w JOIN workflow_status v USING(owner,id) WHERE (w.owner,w.task)=(t.owner,t.id)),'[]'),
 'history',coalesce((SELECT jsonb_agg(to_jsonb(e)-'owner'-'task' ORDER BY e.id DESC) FROM task_events e WHERE e.owner=t.owner AND e.task=t.id),'[]'))
 FROM tasks t WHERE t.owner=$1 AND t.id=$2`, uid(r), sqlID(r))
}
func (a *app) auditLog(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(x)-'owner'),'[]') FROM (SELECT * FROM audit WHERE owner=$1 ORDER BY id DESC LIMIT 100)x`, uid(r))
}
