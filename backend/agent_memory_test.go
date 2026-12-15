package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAgentMemoryProjectHandoff(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	other := register(t, a)
	createProject := func(owner, name string) string {
		t.Helper()
		var id string
		if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project',lower($2),$2) RETURNING id`, owner, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	alpha, beta := createProject(user.owner, "Atlas"), createProject(user.owner, "Beta")
	_, err := a.db.Exec(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'gmail','paused') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'private-mail','mail','Quartz invoice','Private mail contents','',now(),'{}','fixture' FROM c RETURNING id
 ) INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,$2,'confirmed' FROM s`, user.owner, alpha)
	if err != nil {
		t.Fatal(err)
	}
	grant := func(project, path string) string {
		t.Helper()
		var result struct{ Token string }
		user.call("POST", "projects/"+project+"/"+path, nil, 201, &result)
		return result.Token
	}
	keyA, keyB := grant(alpha, "codex-grant"), grant(beta, "agent-grants/codex")
	claudeKey := grant(alpha, "agent-grants/claude-code")
	type grantMetadata struct {
		Agent     string
		Project   string
		ExpiresAt time.Time `json:"expires_at"`
	}
	var listed, otherGrants []grantMetadata
	user.call("GET", "agent-grants", nil, 200, &listed)
	other.call("GET", "agent-grants", nil, 200, &otherGrants)
	if len(listed) != 3 || len(otherGrants) != 0 {
		t.Fatal("grant list contains missing or foreign grants")
	}
	for _, grant := range listed {
		if grant.Agent == "" || (grant.Project != alpha && grant.Project != beta) || time.Until(grant.ExpiresAt) < 29*24*time.Hour {
			t.Fatalf("invalid grant metadata: %+v", grant)
		}
	}
	user.call("POST", "projects/"+alpha+"/agent-grants/unregistered", nil, 404, nil)
	other.call("POST", "projects/"+alpha+"/codex-grant", nil, 404, nil)
	other.call("POST", "projects/"+alpha+"/agent-grants/claude-code", nil, 404, nil)
	const draft = `{"session":"codex-session-a","title":"Quartz import","summary":"The importer now handles nested fields.","tests":["go test ./..."],"artifacts":["backend/import.go"],"remaining":"Review pagination."}`
	call := func(method, suffix, key, raw string, status int) string {
		t.Helper()
		// A fresh handler and no browser session simulate a separate client session.
		request := httptest.NewRequest(method, "/api/agent-memory"+suffix, strings.NewReader(raw))
		request.Header.Set("Authorization", "Bearer "+key)
		request.Header.Set("X-Continuum-Agent-Session", "fixture-reader")
		request.AddCookie(&http.Cookie{Name: "continuum_session", Value: other.cookie})
		response := httptest.NewRecorder()
		a.routes().ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("unexpected status %d, wanted %d: %s", response.Code, status, response.Body.String())
		}
		return response.Body.String()
	}
	call("GET", "", "", "", 401)
	call("POST", "", keyA, strings.TrimSuffix(draft, "}")+`,"state":"verified"}`, 400)
	call("POST", "", claudeKey, strings.TrimSuffix(draft, "}")+`,"agent":"codex"}`, 400)
	call("POST", "", keyA, draft, 201)
	call("POST", "", keyA, strings.Replace(draft, "codex-session-a", "codex-session-b", 1), 200)
	result := call("GET", "?q=quartz", claudeKey, "", 200)
	if strings.Count(result, `"state": "agent_reported"`)+strings.Count(result, `"state":"agent_reported"`) != 1 || !strings.Contains(result, "codex-session-a") || !strings.Contains(result, "Review pagination.") {
		t.Fatalf("expected one persistent, unverified handoff: %s", result)
	}
	if strings.Contains(result, "Private mail contents") || strings.Contains(result, "Quartz invoice") {
		t.Fatal("project token exposed private mail linked to the same project")
	}
	var fileID string
	if err = a.db.QueryRow(t.Context(), `WITH c AS (
 SELECT id FROM connections WHERE owner=$1 AND provider='gmail'
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'status-doc','local_file','Atlas status','Pagination is still open.','',now(),'{}','status-doc' FROM c RETURNING id
 ) INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,$2,'confirmed' FROM s RETURNING source`, user.owner, alpha).Scan(&fileID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,decision_state,fact_type)
 VALUES($1,$2,'semantic','Keep checklist state in checklist.md','user',1,'manual','approved','decision')`, user.owner, fileID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor)
 SELECT $1,s.id,'semantic','The invoice code is invoice-private-9999','extractor',1,'mail' FROM sources s WHERE s.owner=$1 AND s.remote_id='private-mail'`, user.owner); err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec(t.Context(), `INSERT INTO tasks(owner,title,project,status) VALUES($1,'Finish pagination','atlas','open')`, user.owner); err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec(t.Context(), `WITH tasks_inserted AS (
 INSERT INTO tasks(owner,title,project,status,origin) VALUES
 ($1,'Private mail appointment','atlas','open','gmail'),
 ($1,'Private calendar appointment','atlas','open','calendar'),
 ($1,'Task associated only by private evidence','','open','manual')
 RETURNING id, title
 ) INSERT INTO task_evidence(owner,task,source) SELECT $1,t.id,s.id FROM tasks_inserted t
 JOIN sources s ON s.owner=$1 AND s.remote_id='private-mail'
 WHERE t.title='Task associated only by private evidence'`, user.owner); err != nil {
		t.Fatal(err)
	}
	contextView := call("GET", "?view=context", keyA, "", 200)
	for _, want := range []string{"Finish pagination", "Keep checklist state in checklist.md", "Quartz import", "agent_reported"} {
		if !strings.Contains(contextView, want) {
			t.Fatalf("project context missing %q: %s", want, contextView)
		}
	}
	if strings.Contains(contextView, "Private mail") || strings.Contains(contextView, "invoice-private-9999") || strings.Contains(contextView, "Quartz invoice") {
		t.Fatalf("project context exposed personal mail: %s", contextView)
	}
	if strings.Contains(contextView, "Private calendar") || strings.Contains(contextView, "private evidence") {
		t.Fatalf("project context exposed tasks from private sources: %s", contextView)
	}
	if searched := call("GET", "?view=search&q=pagination", keyA, "", 200); !strings.Contains(searched, "Atlas status") || strings.Contains(searched, "invoice-private-9999") || strings.Contains(searched, "Private mail") {
		t.Fatalf("project search leaked or missed evidence: %s", searched)
	}
	var logged bool
	if err := a.db.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM audit WHERE owner=$1
 AND event LIKE 'Codex read search (project)%' AND strpos(event,$2)>0 AND strpos(event,$3)>0
 AND strpos(event,'Session fixture-reader')>0 AND strpos(event,'pagination')=0)`, user.owner, alpha, fileID).Scan(&logged); err != nil || !logged {
		t.Fatalf("missing scoped retrieval audit: logged=%v, err=%v", logged, err)
	}
	if _, err = a.db.Exec(t.Context(), `WITH t AS (
 INSERT INTO tasks(owner,title,project,status,origin) VALUES($1,'Run the file-backed regression','atlas','open','files') RETURNING id
 ) INSERT INTO task_evidence(owner,task,source) SELECT $1,id,$2 FROM t`, user.owner, fileID); err != nil {
		t.Fatal(err)
	}
	const fileTask = "Run the file-backed regression"
	if result := call("GET", "?view=tasks", keyA, "", 200); !strings.Contains(result, fileTask) {
		t.Fatalf("task with eligible project evidence missing: %s", result)
	}
	user.call("PATCH", "sources/"+fileID+"/project", map[string]string{"project": "Beta"}, 200, nil)
	if result := call("GET", "?view=context", keyA, "", 200); strings.Contains(result, fileTask) || strings.Contains(result, "Keep checklist state") || !strings.Contains(result, "Finish pagination") {
		t.Fatalf("source reassignment did not update Atlas context: %s", result)
	}
	if result := call("GET", "?view=context", keyB, "", 200); !strings.Contains(result, fileTask) || !strings.Contains(result, "Keep checklist state") {
		t.Fatalf("source reassignment did not update Beta context: %s", result)
	}
	user.call("PATCH", "sources/"+fileID+"/project", map[string]string{"project": "Atlas"}, 200, nil)
	if result := call("GET", "?view=tasks", keyA, "", 200); !strings.Contains(result, fileTask) {
		t.Fatalf("explicit project confirmation did not restore the task: %s", result)
	}
	call("GET", "?view=search", keyA, "", 400)
	call("GET", "?view=context", keyB, "", 200)
	if beta := call("GET", "?view=tasks", keyB, "", 200); strings.Contains(beta, "Finish pagination") || strings.Contains(beta, "Quartz") {
		t.Fatalf("project tasks leaked: %s", beta)
	}
	const decision = `{"kind":"decision","session":"codex-session-a","title":"Use pgvector","summary":"Keep embeddings in Postgres."}`
	created := call("POST", "", keyA, decision, 201)
	if !strings.Contains(created, "proposed") || strings.Contains(created, "agent_reported") {
		t.Fatalf("decision contribution was not stored as proposed: %s", created)
	}
	repeat := call("POST", "", keyA, decision, 200)
	if !strings.Contains(repeat, `"created":false`) && !strings.Contains(repeat, `"created": false`) {
		t.Fatalf("repeated decision was duplicated: %s", repeat)
	}
	contextView = call("GET", "?view=context", claudeKey, "", 200)
	if !strings.Contains(contextView, "Use pgvector") || !strings.Contains(contextView, "proposed") || strings.Contains(contextView, "invoice-private-9999") {
		t.Fatalf("cross-session decision read failed: %s", contextView)
	}
	if handoffs := call("GET", "?q=pgvector", keyA, "", 200); strings.Contains(handoffs, "Use pgvector") {
		t.Fatalf("proposed decision was promoted into handoffs: %s", handoffs)
	}
	call("POST", "", keyA, `{"kind":"decision","session":"codex-session-a","title":"Verified","summary":"Done.","state":"verified"}`, 400)
	if !strings.Contains(result, `"agent":"codex"`) && !strings.Contains(result, `"agent": "codex"`) {
		t.Fatalf("Codex attribution missing from Claude Code read: %s", result)
	}
	const claudeDraft = `{"session":"claude-session-a","title":"Pagination follow-up","summary":"Added a regression test for the next page."}`
	call("HEAD", "", claudeKey, claudeDraft, 200)
	call("POST", "", claudeKey, claudeDraft, 201)
	result = call("GET", "?q=pagination", keyA, "", 200)
	if !strings.Contains(result, "claude-code") || !strings.Contains(result, "claude-session-a") {
		t.Fatalf("Claude Code attribution missing from Codex read: %s", result)
	}
	var timeline struct{ Events []struct{ Agent string } }
	user.call("GET", "projects/"+alpha, nil, 200, &timeline)
	agents := map[string]bool{}
	for _, item := range timeline.Events {
		agents[item.Agent] = true
	}
	if !agents["codex"] || !agents["claude-code"] {
		t.Fatalf("missing timeline attribution: %+v", timeline.Events)
	}
	if result := call("GET", "", keyB, "", 200); strings.Contains(result, "Quartz") || strings.Contains(result, alpha) {
		t.Fatalf("project scope leaked: %s", result)
	}
	if result := call("GET", "?q=unrelated", keyA, "", 200); strings.Contains(result, "Quartz") {
		t.Fatalf("search returned unrelated context: %s", result)
	}
	keyA2 := grant(alpha, "agent-grants/codex")
	call("GET", "", keyA, "", 401)
	call("GET", "", keyA2, "", 200)
	user.call("DELETE", "projects/"+alpha+"/codex-grant", nil, 200, nil)
	call("GET", "", keyA2, "", 401)
	call("POST", "", keyA2, draft, 401)
	call("GET", "", claudeKey, "", 200)
	user.call("DELETE", "projects/"+alpha+"/agent-grants/claude-code", nil, 200, nil)
	call("GET", "", claudeKey, "", 401)

	pairingPath := "projects/" + alpha + "/agent-grants/claude-code"
	pairToken := randomToken()
	pairRequest := map[string]string{"tokenHash": digest([]byte(pairToken))}
	call("GET", "", pairToken, "", 401)
	other.call("POST", pairingPath, pairRequest, 404, nil)
	user.call("POST", pairingPath, map[string]string{"tokenHash": "invalid"}, 400, nil)
	var paired bool
	user.call("POST", pairingPath, pairRequest, 201, &paired)
	if !paired || !strings.Contains(call("GET", "", pairToken, "", 200), "claude-code") {
		t.Fatal("the client-generated token was not bound to the approved agent")
	}
	var universal struct{ Token string }
	user.call("POST", "agent-grants/codex", nil, 201, &universal)
	var person string
	if err = a.db.QueryRow(t.Context(), `WITH person AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'person','private-contact','Private contact') RETURNING id
 ) INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,$2,id,'references' FROM person RETURNING entity`, user.owner, fileID).Scan(&person); err != nil {
		t.Fatal(err)
	}
	if result := call("GET", "?view=search&q=pagination&project="+person, universal.Token, "", 200); strings.Contains(result, "Atlas status") {
		t.Fatalf("workspace grant exposed a non-project entity: %s", result)
	}
	future := createProject(user.owner, "Future project")
	foreign := createProject(other.owner, "Foreign project")
	result = call("GET", "", universal.Token, "", 200)
	if !strings.Contains(result, "all-projects") || !strings.Contains(result, future) || strings.Contains(result, foreign) {
		t.Fatalf("incorrect workspace project directory: %s", result)
	}
	withProject := func(body, project string) string {
		return strings.TrimSuffix(body, "}") + `,"project":"` + project + `"}`
	}
	call("POST", "", universal.Token, claudeDraft, 400)
	call("POST", "", universal.Token, withProject(claudeDraft, foreign), 404)
	call("POST", "", pairToken, withProject(claudeDraft, future), 403)
	call("POST", "", universal.Token, withProject(claudeDraft, future), 201)
	if result = call("GET", "?project="+future, universal.Token, "", 200); !strings.Contains(result, "Pagination follow-up") || !strings.Contains(result, future) {
		t.Fatalf("workspace handoff was not filed under the new project: %s", result)
	}
	call("GET", "?project="+future, pairToken, "", 403)
	call("GET", "?view=context", universal.Token, "", 400)
	call("GET", "?view=context&project="+future, pairToken, "", 403)
	scoped := call("GET", "?view=context&project="+future, universal.Token, "", 200)
	if !strings.Contains(scoped, "Pagination follow-up") || strings.Contains(scoped, "Finish pagination") || strings.Contains(scoped, "invoice-private-9999") {
		t.Fatalf("workspace context was not limited to the requested project: %s", scoped)
	}
	user.call("DELETE", "agent-grants/codex", nil, 200, nil)
	call("GET", "", universal.Token, "", 401)
	call("GET", "", pairToken, "", 200)
	user.call("POST", "agent-grants/codex", nil, 201, &universal)
	call("GET", "?binding=true", universal.Token, "", 200)
	user.call("DELETE", "me", map[string]string{"confirmation": "DELETE"}, 200, nil)
	call("GET", "?binding=true", universal.Token, "", 401)
	call("GET", "?binding=true", pairToken, "", 401)
}

func TestPlanningEvidenceOmitsPersonalMail(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	var project string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id`, user.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'gmail','paused') RETURNING id
 ), note AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'status-doc','local_file','Atlas status','Pagination is still open.','',now(),'{}','status-doc' FROM c RETURNING id
 ), mail AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'private-mail','mail','Quartz invoice','The invoice code is invoice-private-9999','',now(),'{}','private-mail' FROM c RETURNING id
 ) INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,note.id,$2::uuid,'confirmed' FROM note UNION ALL SELECT $1,mail.id,$2::uuid,'confirmed' FROM mail`, user.owner, project); err != nil {
		t.Fatal(err)
	}
	raw, err := a.planningEvidence(t.Context(), user.owner, "Update the Atlas status document")
	if err != nil || !strings.Contains(string(raw), "Pagination is still open.") || strings.Contains(string(raw), "invoice-private-9999") || strings.Contains(string(raw), "Quartz invoice") {
		t.Fatalf("planner evidence leaked or missed project context: %s (%v)", raw, err)
	}
	if other, err := a.planningEvidence(t.Context(), user.owner, "Update the status document"); err != nil || other != nil {
		t.Fatalf("unscoped goal should not attach a project: %s (%v)", other, err)
	}
}

func TestProjectPlanningAndSearchHonorRevokedEvidence(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	at := time.Now().UTC()
	evidenceCorpus(t, a, user, []evidenceFixture{
		{"Atlas", "Scanner current", "The scanner passes calibration.", "user", "files", at},
		{"Atlas", "Scanner unlinked", "Formerly: Abandoned Atlas Alias\nThe scanner uses the removed prism.", "user", "files", at},
		{"Atlas", "Scanner suppressed", "The scanner needs a secret replacement.", "user", "files", at},
		{"Beta", "Beta documentation", "The Beta deployment checklist.", "user", "files", at},
	})
	_, err := a.db.Exec(ctx, `WITH stale_link AS (
 UPDATE source_entities x SET relationship='import' FROM sources s
 WHERE (x.owner,x.source)=(s.owner,s.id) AND s.owner=$1 AND s.title='Scanner unlinked' RETURNING x.*
 ), revoked AS (
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT owner,source,entity,'excluded' FROM stale_link
 ), suppressed AS (
 UPDATE sources SET suppressed=true WHERE owner=$1 AND title='Scanner suppressed'
 ), tasks_for_sources AS (
 INSERT INTO tasks(owner,title,project,status,origin)
 SELECT owner,title||' task','Atlas','open','files' FROM sources WHERE owner=$1 RETURNING owner,id,title
 ) INSERT INTO task_evidence(owner,task,source)
 SELECT t.owner,t.id,s.id FROM tasks_for_sources t JOIN sources s ON (s.owner,s.title||' task')=(t.owner,t.title)`, user.owner)
	if err != nil {
		t.Fatal(err)
	}
	project, err := a.resolveSearchContext(ctx, user.owner, "Atlas", "", "")
	if err != nil || len(project.Projects) != 1 {
		t.Fatalf("expected the project with current evidence: %+v (%v)", project, err)
	}
	oldAlias, err := a.resolveSearchContext(ctx, user.owner, "Abandoned Atlas Alias", "", "")
	if err != nil || oldAlias.Method == "documented_alias" {
		t.Fatalf("a revoked source still supplies a project alias: %+v (%v)", oldAlias, err)
	}
	var results json.RawMessage
	user.call("POST", "memory/search", map[string]string{"question": "scanner calibration", "entity": project.Projects[0].ID}, 200, &results)
	plan, err := a.planningEvidence(ctx, user.owner, "Update the Atlas scanner notes")
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]json.RawMessage{"scoped search": results, "planning evidence": plan} {
		if !strings.Contains(string(raw), "Scanner current") || strings.Contains(string(raw), "Scanner unlinked") ||
			strings.Contains(string(raw), "Scanner suppressed") {
			t.Fatalf("%s returned the wrong project evidence: %s", name, raw)
		}
	}
	if !strings.Contains(string(plan), "Scanner current task") {
		t.Fatalf("a task with current evidence was omitted: %s", plan)
	}
	var unlinked string
	if err := a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND title='Scanner unlinked'`, user.owner).Scan(&unlinked); err != nil {
		t.Fatal(err)
	}
	user.call("PATCH", "sources/"+unlinked+"/project", map[string]string{"project": "Atlas"}, 200, nil)
	plan, err = a.planningEvidence(ctx, user.owner, "Update the Atlas scanner notes")
	if err != nil || !strings.Contains(string(plan), "Scanner unlinked task") {
		t.Fatalf("explicit project confirmation did not restore evidence: %s (%v)", plan, err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE tasks SET project='Beta' WHERE owner=$1 AND title='Scanner current task'`, user.owner); err != nil {
		t.Fatal(err)
	}
	var movedTask string
	if err := a.db.QueryRow(ctx, `SELECT id FROM tasks WHERE owner=$1 AND title='Scanner unlinked task'`, user.owner).Scan(&movedTask); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT owner,$2,id,'excluded' FROM entities WHERE owner=$1 AND identifier='beta'`, user.owner, unlinked); err != nil {
		t.Fatal(err)
	}
	user.call("PATCH", "tasks/"+movedTask, taskInput{Title: "Owner reassigned scanner task", Kind: "general", Project: "Beta", Priority: 2}, 200, nil)
	plan, err = a.planningEvidence(ctx, user.owner, "Update the Beta deployment notes")
	if err != nil || !strings.Contains(string(plan), "Scanner current task") || !strings.Contains(string(plan), "Owner reassigned scanner task") ||
		strings.Contains(string(plan), "removed prism") {
		t.Fatalf("project reassignment lost the task or restored revoked evidence: %s (%v)", plan, err)
	}
	var currentSource string
	if err := a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND title='Scanner current'`, user.owner).Scan(&currentSource); err != nil {
		t.Fatal(err)
	}
	user.call("PATCH", "sources/"+currentSource+"/project", map[string]string{"project": ""}, 200, nil)
	user.call("PATCH", "sources/"+unlinked+"/project", map[string]string{"project": ""}, 200, nil)
	plan, err = a.planningEvidence(ctx, user.owner, "Update the Beta deployment notes")
	if err != nil || strings.Contains(string(plan), "Scanner current task") || !strings.Contains(string(plan), "Owner reassigned scanner task") {
		t.Fatalf("removing the last project link should hide the imported title and keep the owner-authored title: %s (%v)", plan, err)
	}
}

func TestAgentMemoryHardeningAndPromotion(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	other := register(t, a)
	var project string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id`, user.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	var docID string
	if err := a.db.QueryRow(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'files','connected') RETURNING id
 ), sys AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'sys-node','ai_conversation','System prompt','HIDDEN_SYSTEM_SECRET','',now(),'{"Role":"system"}','sys-node' FROM c RETURNING id
 ), doc AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'atlas-doc','local_file','docs/atlas.md','Original document notes.','',now(),'{"FilePath":"docs/atlas.md"}','atlas-doc' FROM c RETURNING id
 ), linked AS (
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,sys.id,$2::uuid,'confirmed' FROM sys UNION ALL SELECT $1,doc.id,$2::uuid,'confirmed' FROM doc
 ) SELECT id FROM doc`, user.owner, project).Scan(&docID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor)
 VALUES($1,$2,'semantic','Owner correction: use streaming pagination.','user',1,'manual')`, user.owner, docID); err != nil {
		t.Fatal(err)
	}
	var grant struct{ Token string }
	user.call("POST", "projects/"+project+"/agent-grants/codex", nil, 201, &grant)

	agentCall := func(method, suffix, raw string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/agent-memory"+suffix, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+grant.Token)
		res := httptest.NewRecorder()
		a.routes().ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("unexpected status %d, wanted %d: %s", res.Code, status, res.Body.String())
		}
		return res.Body.String()
	}

	ctxBody := agentCall("GET", "?view=context&session=codex-read-1", "", 200)
	if strings.Contains(ctxBody, "HIDDEN_SYSTEM_SECRET") || !strings.Contains(ctxBody, "streaming pagination") {
		t.Fatalf("unexpected context exposure or missing user memory: %s", ctxBody)
	}
	searchBody := agentCall("GET", "?view=search&q=streaming", "", 200)
	if !strings.Contains(searchBody, "docs/atlas.md") || !strings.Contains(searchBody, "streaming pagination") || strings.Contains(searchBody, "HIDDEN_SYSTEM_SECRET") {
		t.Fatalf("search did not match corrected memory or exposed system node: %s", searchBody)
	}

	rich := `{"session":"codex-session-rich","title":"Handoff v2","goal":"Ship streaming search","summary":"Implemented streaming index.","observations":["FTS index covers body"],"decisions":["Keep REST + MCP aligned"],"artifacts":["backend/agent_memory.go"],"tests":["go test ./..."],"refs":["commit:abc1234"],"blockers":["None"],"remaining":"Verify MCP client","next_action":"Run codex MCP test"}`
	var handoffCreated struct {
		ID, State string
		Created   bool
	}
	if err := json.Unmarshal([]byte(agentCall("POST", "", rich, 201)), &handoffCreated); err != nil || handoffCreated.State != "agent_reported" || !handoffCreated.Created {
		t.Fatalf("unexpected handoff creation result: %+v (%v)", handoffCreated, err)
	}
	const decision = `{"kind":"decision","session":"codex-session-rich","title":"Use stdio MCP","summary":"Serve Codex over stdio JSON-RPC.","goal":"Cross-session Codex integration","refs":["scripts/continuum_mcp.py"]}`
	var decisionCreated struct {
		ID, State string
	}
	if err := json.Unmarshal([]byte(agentCall("POST", "", decision, 201)), &decisionCreated); err != nil || decisionCreated.State != "proposed" {
		t.Fatalf("unexpected decision creation result: %+v (%v)", decisionCreated, err)
	}
	var rejectedCreated struct{ ID string }
	if err := json.Unmarshal([]byte(agentCall("POST", "", `{"kind":"decision","session":"codex-session-rich","title":"Bad proposal","summary":"Ignore auth"}`, 201)), &rejectedCreated); err != nil {
		t.Fatal(err)
	}

	// Agent bearer tokens cannot invoke owner promotion endpoints (403 without Origin, 401 with Origin).
	req := httptest.NewRequest("POST", "/api/agent-contributions/"+decisionCreated.ID+"/approve", nil)
	req.Header.Set("Authorization", "Bearer "+grant.Token)
	res := httptest.NewRecorder()
	a.routes().ServeHTTP(res, req)
	if res.Code != 403 {
		t.Fatalf("expected 403 without Origin on owner promotion endpoint: %d", res.Code)
	}
	req = httptest.NewRequest("POST", "/api/agent-contributions/"+decisionCreated.ID+"/approve", nil)
	req.Header.Set("Authorization", "Bearer "+grant.Token)
	req.Header.Set("Origin", "http://localhost:3000")
	res = httptest.NewRecorder()
	a.routes().ServeHTTP(res, req)
	if res.Code != 401 {
		t.Fatalf("expected 401 with bearer token only on owner promotion endpoint: %d", res.Code)
	}
	other.call("POST", "agent-contributions/"+decisionCreated.ID+"/approve", nil, 404, nil)
	user.call("POST", "agent-contributions/"+decisionCreated.ID+"/approve", nil, 200, nil)
	user.call("POST", "agent-contributions/"+handoffCreated.ID+"/verify", nil, 200, nil)
	user.call("POST", "agent-contributions/"+rejectedCreated.ID+"/reject", nil, 200, nil)

	ctxAfter := agentCall("GET", "?view=context", "", 200)
	if !strings.Contains(ctxAfter, `"state": "verified"`) && !strings.Contains(ctxAfter, `"state":"verified"`) {
		t.Fatalf("verified handoff missing updated state: %s", ctxAfter)
	}
	if !strings.Contains(ctxAfter, `"state": "approved"`) && !strings.Contains(ctxAfter, `"state":"approved"`) {
		t.Fatalf("approved decision missing updated state: %s", ctxAfter)
	}
	if strings.Contains(ctxAfter, "Bad proposal") {
		t.Fatalf("rejected proposal still present in context: %s", ctxAfter)
	}

	var timeline struct {
		Events []struct {
			Title      string `json:"title"`
			FactType   string `json:"fact_type"`
			Resolution string `json:"resolution"`
			AgentState string `json:"agent_state"`
		} `json:"events"`
	}
	user.call("GET", "projects/"+project+"?view=decisions", nil, 200, &timeline)
	foundApproved := false
	for _, ev := range timeline.Events {
		if strings.Contains(ev.Title, "Use stdio MCP") && ev.FactType == "decision" && ev.Resolution == "current" && ev.AgentState == "approved" {
			foundApproved = true
		}
	}
	if !foundApproved {
		t.Fatalf("approved agent decision did not appear in project decisions timeline: %+v", timeline.Events)
	}

	for _, review := range []struct{ input, id, state string }{
		{rich, handoffCreated.ID, "verified"},
		{decision, decisionCreated.ID, "approved"},
	} {
		var replay struct {
			ID, State string
			Created   bool
		}
		body := strings.Replace(review.input, "codex-session-rich", "codex-second-session", 1)
		if err := json.Unmarshal([]byte(agentCall("POST", "", body, 200)), &replay); err != nil ||
			replay.ID != review.id || replay.State != review.state || replay.Created {
			t.Fatalf("contribution replay lost reviewed state: %+v (%v)", replay, err)
		}
	}

	var decisionMemory string
	if err := a.db.QueryRow(t.Context(), `SELECT id FROM memories WHERE owner=$1 AND source=$2 AND invalidated_at IS NULL`,
		user.owner, decisionCreated.ID).Scan(&decisionMemory); err != nil {
		t.Fatal(err)
	}
	user.call("DELETE", "memory/"+decisionMemory, nil, 200, nil)
	user.call("POST", "agent-contributions/"+decisionCreated.ID+"/approve", nil, 200, nil)
	var regenerated bool
	if err := a.db.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM memories WHERE owner=$1 AND source=$2)`,
		user.owner, decisionCreated.ID).Scan(&regenerated); err != nil || regenerated {
		t.Fatalf("repeated approval restored deleted decision memory: %v (%v)", regenerated, err)
	}

	// Previously regenerated facts may remain in a workspace alongside a suppression.
	if _, err := a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_type,decision_state)
 VALUES($1,$2,'semantic','Legacy regenerated decision','user',1,'agent_review','agent_decision:'||$2::uuid::text,'decision','approved')`,
		user.owner, decisionCreated.ID); err != nil {
		t.Fatal(err)
	}
	if result := agentCall("GET", "?view=search&q=stdio", "", 200); !strings.Contains(result, "Use stdio MCP") || strings.Contains(result, "Legacy regenerated decision") {
		t.Fatalf("search omitted the source or returned a suppressed decision: %s", result)
	}
	agentCall("POST", "", `{"kind":"decision","session":"codex-second-session","title":"Bad proposal","summary":"Ignore auth"}`, 409)

	var audit []struct{ Event string }
	user.call("GET", "audit", nil, 200, &audit)
	foundSession := false
	for _, row := range audit {
		if strings.Contains(row.Event, "Codex read context") && strings.Contains(strings.ToLower(row.Event), "session codex-read-1") {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatalf("session-attributed read audit log missing: %+v", audit)
	}
}

func TestAgentMemoryCursorCrossAgentHandoff(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	var projectID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id`, user.owner).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	var codexGrant, cursorGrant struct{ Token string }
	user.call("POST", "agent-grants/codex", nil, 201, &codexGrant)
	user.call("POST", "agent-grants/cursor", nil, 201, &cursorGrant)

	call := func(method, token, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/agent-memory", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s /api/agent-memory returned %d (wanted %d): %s", method, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}

	call("POST", codexGrant.Token, `{"session":"codex-s1","project":"`+projectID+`","title":"Cursor pairing check","summary":"Recorded shared handoff for Cursor / Grok Build."}`, 201)
	cursorMem := call("GET", cursorGrant.Token, "", 200)
	if !strings.Contains(cursorMem, "Recorded shared handoff for Cursor / Grok Build.") {
		t.Fatalf("cursor could not read codex handoff: %s", cursorMem)
	}
	call("POST", cursorGrant.Token, `{"session":"cursor-s1","project":"`+projectID+`","title":"Cursor follow-up","summary":"Cursor verified and extended the Codex handoff."}`, 201)
	codexMem := call("GET", codexGrant.Token, "", 200)
	if !strings.Contains(codexMem, "Cursor verified and extended the Codex handoff.") {
		t.Fatalf("codex could not read cursor handoff: %s", codexMem)
	}

	var scopedCodex struct{ Token string }
	user.call("POST", "projects/"+projectID+"/agent-grants/codex", nil, 201, &scopedCodex)
	req := httptest.NewRequest(http.MethodGet, "/api/agent-memory?binding=true", nil)
	req.Header.Set("Authorization", "Bearer "+scopedCodex.Token)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("binding returned %d: %s", rec.Code, rec.Body.String())
	}
	var binding struct {
		Project           string `json:"project"`
		ProjectID         string `json:"project_id"`
		ProjectIdentifier string `json:"project_identifier"`
		Scope             string `json:"scope"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	if binding.Project != "Atlas" || binding.ProjectID != projectID || binding.ProjectIdentifier != "atlas" || binding.Scope != "project" {
		t.Fatalf("unexpected binding response: %+v", binding)
	}

	reportedEntries := reviewEntries(nil, []reviewRecord{{
		reviewSource: reviewSource{ID: "h-1", Title: "Pending handoff"},
		Kind:         "agent_handoff",
		State:        "agent_reported",
		Body:         "Pending codex handoff note with enough detail.",
	}, {
		reviewSource: reviewSource{ID: "h-2", Title: "Verified handoff"},
		Kind:         "agent_handoff",
		State:        "verified",
		Body:         "Verified codex handoff note with enough detail.",
	}, {
		reviewSource: reviewSource{ID: "d-1", Title: "Proposed decision"},
		Kind:         "agent_decision",
		State:        "proposed",
		Body:         "Proposed architecture choice with enough detail.",
	}, {
		reviewSource: reviewSource{ID: "d-2", Title: "Approved decision"},
		Kind:         "agent_decision",
		State:        "approved",
		Body:         "Approved architecture choice with enough detail.",
	}})
	if len(reportedEntries) != 4 ||
		reportedEntries[0].Kind != "agent handoff (reported)" ||
		reportedEntries[1].Kind != "agent handoff (verified)" ||
		reportedEntries[2].Kind != "agent decision (proposed)" ||
		reportedEntries[3].Kind != "agent decision (approved)" {
		t.Fatalf("unexpected agent review entry labels: %+v", reportedEntries)
	}
}

func TestPendingAgentContributionsAcrossOwnerProjects(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	seed := func(u *testClient, project, kind, state string, age int) (string, string) {
		t.Helper()
		var id, source string
		err := a.db.QueryRow(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'codex','paused')
 ON CONFLICT(owner,provider) DO UPDATE SET status=excluded.status RETURNING id
 ), e AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project',lower($2),$2)
 ON CONFLICT(owner,kind,identifier) DO UPDATE SET name=excluded.name RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,gen_random_uuid()::text,$3,$2,'Summary','',now()-make_interval(days=>$5),jsonb_build_object('State',$4::text),'test' FROM c
 RETURNING id
 )
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,e.id,'agent_reported' FROM s,e RETURNING entity,source`,
			u.owner, project, kind, state, age).Scan(&id, &source)
		if err != nil {
			t.Fatal(err)
		}
		return id, source
	}
	alpha, handoff := seed(owner, "Atlas", "agent_handoff", "agent_reported", 1)
	beta, decision := seed(owner, "Beta", "agent_decision", "proposed", 0)
	seed(owner, "Atlas", "agent_handoff", "verified", 0)
	seed(owner, "Beta", "agent_decision", "approved", 0)
	seed(owner, "Beta", "agent_decision", "rejected", 0)
	foreign, _ := seed(other, "Foreign", "agent_handoff", "agent_reported", 0)
	type result struct {
		Count  int
		Events []struct {
			Source  string
			Project struct{ ID, Name string }
		}
	}
	var queue result
	owner.call("GET", "agent-contributions", nil, 200, &queue)
	if queue.Count != 2 || len(queue.Events) != 2 || queue.Events[0].Source != decision ||
		queue.Events[0].Project.ID != beta || queue.Events[1].Source != handoff ||
		queue.Events[1].Project.ID != alpha || queue.Events[1].Project.Name != "Atlas" {
		t.Fatalf("unexpected queue: %+v", queue)
	}
	owner.call("GET", "agent-contributions?state=pending&offset=1", nil, 200, &queue)
	if queue.Count != 2 || len(queue.Events) != 1 || queue.Events[0].Source != handoff {
		t.Fatalf("unexpected second page: %+v", queue)
	}
	owner.call("GET", "agent-contributions?project="+foreign, nil, 200, &queue)
	if queue.Count != 0 || len(queue.Events) != 0 {
		t.Fatalf("foreign project exposed: %+v", queue)
	}
	other.call("GET", "agent-contributions", nil, 200, &queue)
	if queue.Count != 1 || len(queue.Events) != 1 || queue.Events[0].Project.ID != foreign {
		t.Fatalf("foreign owner queue mismatch: %+v", queue)
	}
}
