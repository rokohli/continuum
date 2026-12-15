package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemainingSourceEntityRevocationConsumers(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	ctx := t.Context()

	var connID, atlasID, betaID, activeSrc, unlinkedSrc, suppressedSrc, convID, batchID string
	err := a.db.QueryRow(ctx, `WITH c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'chatgpt','import') RETURNING id
 ), atlas AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), beta AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','beta','Beta') RETURNING id
 ), imp AS (
 INSERT INTO imports(owner,provider,filename,status) VALUES($1,'chatgpt','export.json','completed') RETURNING id
 ), conv AS (
 INSERT INTO import_conversations(owner,batch,provider_id,title,category,current_node,metadata,messages,reference_messages,selected)
 SELECT $1,imp.id,'conv-1','Atlas thread','chat','n1','{}',2,1,true FROM imp RETURNING id
 ), srcs AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash,suppressed)
 SELECT $1,c.id,v.remote,'ai_conversation',v.title,v.body,'',v.at,'{"Created":true}'::jsonb,v.remote,v.suppressed
 FROM c CROSS JOIN (VALUES
  ('active-src','Active Atlas note','Atlas calibration notes.',now()-interval '2 days',false),
  ('unlinked-src','Unlinked note','Unlinked prism detail.',now()-interval '1 day',false),
  ('suppressed-src','Suppressed note','Secret suppressed body.',now()-interval '12 hours',true)
 ) v(remote,title,body,at,suppressed) RETURNING id,remote_id
 ), ev AS (
 INSERT INTO import_evidence(owner,batch,conversation,source,ordinal,part)
 SELECT $1,imp.id,conv.id,s.id,row_number() OVER (ORDER BY s.remote_id),1 FROM imp,conv,srcs s
 ), links AS (
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,s.id,atlas.id,'confirmed' FROM srcs s,atlas WHERE s.remote_id='active-src'
 UNION ALL SELECT $1,s.id,atlas.id,'import' FROM srcs s,atlas WHERE s.remote_id IN ('unlinked-src','suppressed-src')
 UNION ALL SELECT $1,s.id,atlas.id,'excluded' FROM srcs s,atlas WHERE s.remote_id='unlinked-src'
 UNION ALL SELECT $1,s.id,beta.id,'confirmed' FROM srcs s,beta WHERE s.remote_id='unlinked-src'
 )
 SELECT c.id,atlas.id,beta.id,
  (SELECT id FROM srcs WHERE remote_id='active-src'),
  (SELECT id FROM srcs WHERE remote_id='unlinked-src'),
  (SELECT id FROM srcs WHERE remote_id='suppressed-src'),
  conv.id,imp.id
 FROM c,atlas,beta,conv,imp`, owner.owner).
		Scan(&connID, &atlasID, &betaID, &activeSrc, &unlinkedSrc, &suppressedSrc, &convID, &batchID)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = connID, convID

	// 1. sourceDetail omits excluded projects and hides suppressed or foreign sources.
	var unlinkedDetail struct {
		Projects []string `json:"projects"`
	}
	owner.call("GET", "sources/"+unlinkedSrc, nil, 200, &unlinkedDetail)
	if len(unlinkedDetail.Projects) != 1 || unlinkedDetail.Projects[0] != "Beta" {
		t.Fatalf("sourceDetail exposed excluded project: %+v", unlinkedDetail.Projects)
	}
	owner.call("GET", "sources/"+suppressedSrc, nil, 404, nil)
	other.call("GET", "sources/"+activeSrc, nil, 404, nil)

	// 2. entities counts only unsuppressed, active links.
	var entityList []struct {
		ID            string `json:"id"`
		EvidenceCount int    `json:"evidence_count"`
	}
	owner.call("GET", "entities", nil, 200, &entityList)
	counts := map[string]int{}
	for _, ent := range entityList {
		counts[ent.ID] = ent.EvidenceCount
	}
	if counts[atlasID] != 1 || counts[betaID] != 1 {
		t.Fatalf("entities counted excluded or suppressed links: %+v", counts)
	}

	// 3. importListing counts only unsuppressed, non-excluded entities.
	var imports []struct {
		ID       string `json:"id"`
		Entities int    `json:"entities"`
	}
	owner.call("GET", "imports", nil, 200, &imports)
	if len(imports) != 1 || imports[0].ID != batchID || imports[0].Entities != 2 {
		t.Fatalf("importListing counted excluded/suppressed entities: %+v", imports)
	}

	// 4. taskDetail review_evidence excludes unlinked sources even with dual import+excluded rows.
	var candidateTask string
	if err := a.db.QueryRow(ctx, `WITH t AS (
 INSERT INTO tasks(owner,title,project,status,origin) VALUES($1,'Review Atlas historical candidate','atlas','historical_candidate','import') RETURNING id
 ) INSERT INTO task_evidence(owner,task,source) SELECT $1,t.id,$2 FROM t RETURNING task`, owner.owner, activeSrc).Scan(&candidateTask); err != nil {
		t.Fatal(err)
	}
	var detail struct {
		ReviewEvidence []struct {
			ID string `json:"id"`
		} `json:"review_evidence"`
	}
	owner.call("GET", "tasks/"+candidateTask, nil, 200, &detail)
	for _, ev := range detail.ReviewEvidence {
		if ev.ID == unlinkedSrc || ev.ID == suppressedSrc {
			t.Fatalf("taskDetail review_evidence exposed unlinked/suppressed source: %+v", detail.ReviewEvidence)
		}
	}

	// 5. assistantProjectWork omits tasks/sources linked only via unlinked (import+excluded) sources.
	var staleTaskID string
	if err := a.db.QueryRow(ctx, `WITH t AS (
 INSERT INTO tasks(owner,title,project,status,origin) VALUES($1,'Unlinked prism followup','','open','import') RETURNING id
 ) INSERT INTO task_evidence(owner,task,source) SELECT $1,t.id,$2 FROM t RETURNING task`, owner.owner, unlinkedSrc).Scan(&staleTaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `DELETE FROM task_evidence WHERE owner=$1 AND task=$2 AND source=$3`, owner.owner, candidateTask, activeSrc); err != nil {
		t.Fatal(err)
	}
	var workReply assistantReply
	owner.call("POST", "memory/search", map[string]any{"question": "What should I work on next for Atlas?", "assistant": true}, 200, &workReply)
	for _, item := range workReply.Items {
		if item.Task == staleTaskID || strings.Contains(item.Title, "Unlinked prism") {
			t.Fatalf("assistantProjectWork surfaced task from unlinked source: %+v", workReply)
		}
	}

	// Remove active link from Atlas too; fallback citations in assistantProjectWork must not show unlinkedSrc.
	owner.call("PATCH", "sources/"+activeSrc+"/project", map[string]string{"project": ""}, 200, nil)
	if _, err := a.db.Exec(ctx, `UPDATE source_entities SET relationship='confirmed' WHERE owner=$1 AND source=$2 AND entity=$3`, owner.owner, unlinkedSrc, atlasID); err == nil {
		// Re-exclude via dual import+excluded rows to simulate stale link.
		_, _ = a.db.Exec(ctx, `DELETE FROM source_entities WHERE owner=$1 AND source=$2 AND entity=$3`, owner.owner, unlinkedSrc, atlasID)
		_, _ = a.db.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'import'),($1,$2,$3,'excluded')`, owner.owner, unlinkedSrc, atlasID)
	}
	var fallbackReply assistantReply
	owner.call("POST", "memory/search", map[string]any{"question": "What should I work on for Atlas?", "entity": atlasID, "assistant": true}, 200, &fallbackReply)
	for _, c := range fallbackReply.Citations {
		if c.ID == unlinkedSrc || c.ID == suppressedSrc {
			t.Fatalf("assistantProjectWork fallback cited unlinked/suppressed source: %+v", fallbackReply.Citations)
		}
	}
}

func TestRevokedSharedHandoffAndCodingReceiptsIsolation(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	ctx := t.Context()
	const repo = "fixture/atlas"
	const base = "1111111111111111111111111111111111111111"
	spool := t.TempDir()
	registryPath := filepath.Join(spool, "status.json")
	t.Setenv("CODING_OWNER_ID", owner.owner)
	t.Setenv("CODING_REPOSITORIES", repo)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", registryPath)
	rawRegistry, _ := json.Marshal(codingRegistry{
		UpdatedAt:    time.Now(),
		Repositories: map[string]string{repo: base},
		Providers:    []codingRunnerProvider{{Agent: "codex", Model: "fixture-codex", Intents: []string{"coding", "review"}}},
	})
	if err := atomicFile(registryPath, rawRegistry); err != nil {
		t.Fatal(err)
	}

	var proposal struct{ ID, Hash string }
	owner.call("POST", "runs", map[string]any{"tool": "coding.run", "payload": action{
		Repository: repo, Agent: "codex", Intent: "coding", Prompt: "Fix revocation leak in receipts",
	}}, 201, &proposal)
	owner.call("POST", "runs/"+proposal.ID+"/approve", map[string]string{"hash": proposal.Hash}, 200, nil)
	dir := filepath.Join(spool, proposal.ID)
	if err := atomicFile(filepath.Join(dir, "result.json"), []byte(`{
		"status":"observed",
		"result":{"provider":"codex","model":"fixture-codex","base":"`+base+`","session":"codex-rev-1","summary":"Unique marker SECRET_HANDOFF_BODY applied.","files":["backend/api.go"],"commands":[{"command":"go test ./...","exitCode":0}]}
	}`)); err != nil {
		// Create directory first if dispatchCoding hasn't run yet.
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := atomicFile(filepath.Join(dir, "result.json"), []byte(`{
			"status":"observed",
			"result":{"provider":"codex","model":"fixture-codex","base":"`+base+`","session":"codex-rev-1","summary":"Unique marker SECRET_HANDOFF_BODY applied.","files":["backend/api.go"],"commands":[{"command":"go test ./...","exitCode":0}]}
		}`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}

	var repoID, handoffID string
	if err := a.db.QueryRow(ctx, `SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier=$2`, owner.owner, repo).Scan(&repoID); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND kind='agent_handoff' AND remote_id=$2`, owner.owner, "coding-run:"+proposal.ID).Scan(&handoffID); err != nil {
		t.Fatal(err)
	}

	// Keep another active source on repoID so the repository entity remains after revoking the coding handoff.
	if _, err := a.db.Exec(ctx, `WITH c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'files','connected') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'repo-readme','local_file','README.md','Repository overview.','',now(),'{"FilePath":"README.md","FileSection":1}'::jsonb,'readme' FROM c RETURNING id
 ) INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,$2,'confirmed' FROM s`, owner.owner, repoID); err != nil {
		t.Fatal(err)
	}

	// Cross-owner isolation on runs, export, and agent contribution review.
	other.call("GET", "runs/"+proposal.ID, nil, 404, nil)
	other.call("GET", "projects/"+repoID+"/export", nil, 404, nil)
	other.call("POST", "agent-contributions/"+handoffID+"/verify", nil, 404, nil)

	// Export and agent-memory contain the handoff before deletion.
	var grant struct{ Token string }
	owner.call("POST", "projects/"+repoID+"/agent-grants/codex", nil, 201, &grant)
	var beforeExport json.RawMessage
	owner.call("GET", "projects/"+repoID+"/export", nil, 200, &beforeExport)
	if !strings.Contains(string(beforeExport), "SECRET_HANDOFF_BODY") {
		t.Fatalf("expected handoff in project export before revocation: %s", beforeExport)
	}

	// Delete/suppress the handoff source and verify it disappears from all downstream consumers including codingHandoffs fallback.
	owner.call("DELETE", "sources/"+handoffID, nil, 200, nil)

	var afterExport json.RawMessage
	owner.call("GET", "projects/"+repoID+"/export", nil, 200, &afterExport)
	if strings.Contains(string(afterExport), "SECRET_HANDOFF_BODY") || strings.Contains(string(afterExport), handoffID) {
		t.Fatalf("revoked handoff remained in project export: %s", afterExport)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/agent-memory?view=context", nil)
	req.Header.Set("Authorization", "Bearer "+grant.Token)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "SECRET_HANDOFF_BODY") {
		t.Fatalf("revoked handoff remained in agent-memory context (%d): %s", rec.Code, rec.Body.String())
	}

	handoffPrompt, err := a.codingHandoffs(ctx, owner.owner, repo, "revocation leak receipts")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(handoffPrompt, "SECRET_HANDOFF_BODY") {
		t.Fatalf("revoked coding-run handoff resurfaced via runs fallback in codingHandoffs: %s", handoffPrompt)
	}

	// Audit log and diagnostics redact bearer tokens and handoff bodies.
	var audit []struct{ Event string }
	owner.call("GET", "audit", nil, 200, &audit)
	for _, entry := range audit {
		if strings.Contains(entry.Event, grant.Token) || strings.Contains(entry.Event, "SECRET_HANDOFF_BODY") {
			t.Fatalf("audit leaked token or revoked body: %q", entry.Event)
		}
	}
	var diag json.RawMessage
	owner.call("GET", "diagnostics", nil, 200, &diag)
	if strings.Contains(string(diag), grant.Token) || strings.Contains(string(diag), "SECRET_HANDOFF_BODY") {
		t.Fatalf("diagnostics leaked token or revoked body: %s", diag)
	}
}

func TestEmbeddingsAndChatRetentionRevocation(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	ctx := t.Context()

	// Mock local Ollama embedding endpoint.
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/api/tags":
			return respond(200, `{"models":[{"name":"all-minilm:latest","digest":"sha256:0123456789abcdef0123456789abcdef"}]}`), nil
		case r.URL.Path == "/api/show":
			return respond(200, `{}`), nil
		case r.URL.Path == "/api/embed":
			return respond(200, `{"embeddings":[[0.1,0.2,0.3,0.4]]}`), nil
		default:
			return respond(404, `{}`), nil
		}
	})
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")
	cfg := defaults()
	cfg.EmbeddingModel = "all-minilm"
	owner.call("PATCH", "settings", cfg, 200, nil)

	var connID, keepSrc, delSrc, memDelSrc string
	err := a.db.QueryRow(ctx, `WITH c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'gmail','connected') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,v.r,'mail',v.t,v.b,'',now(),'{}',v.r
 FROM c CROSS JOIN (VALUES
  ('keep','Retained source','Retained content',false),
  ('del-src','Revoked source','Revoked body',false),
  ('del-mem','Memory-deleted source','Original keyword text',false)
 ) v(r,t,b,s) RETURNING id,remote_id
 )
 SELECT c.id,
  (SELECT id FROM s WHERE remote_id='keep'),
  (SELECT id FROM s WHERE remote_id='del-src'),
  (SELECT id FROM s WHERE remote_id='del-mem')
 FROM c`, owner.owner).Scan(&connID, &keepSrc, &delSrc, &memDelSrc)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.rebuildEmbeddings(ctx, owner.owner, connID, "all-minilm"); err != nil {
		t.Fatal(err)
	}
	var embedCount int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE owner=$1`, owner.owner).Scan(&embedCount); err != nil || embedCount != 3 {
		t.Fatalf("expected 3 embeddings, got %d (%v)", embedCount, err)
	}

	// Deleting a source removes its embedding and prevents rebuildEmbeddings from re-creating it.
	owner.call("DELETE", "sources/"+delSrc, nil, 200, nil)
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE owner=$1 AND source=$2`, owner.owner, delSrc).Scan(&embedCount); err != nil || embedCount != 0 {
		t.Fatalf("deleted source retained embedding: %d (%v)", embedCount, err)
	}

	// Deleting a fact_key='' memory removes its embedding and adds a suppression marker.
	var memID string
	if err := a.db.QueryRow(ctx, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key)
 VALUES($1,$2,'semantic','Delete me','extracted',0.8,'fixture','') RETURNING id`, owner.owner, memDelSrc).Scan(&memID); err != nil {
		t.Fatal(err)
	}
	owner.call("DELETE", "memory/"+memID, nil, 200, nil)
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE owner=$1 AND source=$2`, owner.owner, memDelSrc).Scan(&embedCount); err != nil || embedCount != 0 {
		t.Fatalf("memory deletion retained embedding: %d (%v)", embedCount, err)
	}
	if err := a.rebuildEmbeddings(ctx, owner.owner, connID, "all-minilm"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE owner=$1`, owner.owner).Scan(&embedCount); err != nil || embedCount != 1 {
		t.Fatalf("rebuildEmbeddings re-embedded suppressed source or memory: %d (%v)", embedCount, err)
	}

	// Home turn retention: caps at 30, returns newest 20, isolates owners, and clearHomeTurns deletes all.
	homeThread, err := insertAssistantThread(ctx, a.db, owner.owner, "Home retention", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 32; i++ {
		rec := httptest.NewRecorder()
		a.finishHomeTurn(rec, ctx, owner.owner, homeThread, "Question "+string(rune('A'+(i%26))), homeReply{assistantReply: assistantReply{Answer: "Reply"}})
	}
	var storedCount int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM home_turns WHERE owner=$1`, owner.owner).Scan(&storedCount); err != nil || storedCount != 30 {
		t.Fatalf("expected 30 retained home_turns, got %d (%v)", storedCount, err)
	}
	var visible []json.RawMessage
	owner.call("GET", "assistant/turns", nil, 200, &visible)
	if len(visible) != 20 {
		t.Fatalf("expected 20 visible turns, got %d", len(visible))
	}
	var otherVisible []json.RawMessage
	other.call("GET", "assistant/turns", nil, 200, &otherVisible)
	if len(otherVisible) != 0 {
		t.Fatalf("cross-owner home_turns leaked: %d", len(otherVisible))
	}
	owner.call("DELETE", "assistant/turns", nil, 200, nil)
	owner.call("GET", "assistant/turns", nil, 200, &visible)
	if len(visible) != 0 {
		t.Fatalf("clearHomeTurns did not clear turns: %d", len(visible))
	}

	// enforceRetention removes expired mail sources while retaining local_file, ai_conversation, and executing-run sources.
	var oldMail, oldFile, oldImport, execMail string
	err = a.db.QueryRow(ctx, `WITH file_c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'files','connected') RETURNING id
 ), imp_c AS (
 INSERT INTO connections(owner,provider,status) VALUES($1,'chatgpt','import') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES
  ($1,$2,'ret-old-mail','mail','Expired mail','Old mail body','',now()-interval '400 days','{}','ret1'),
  ($1,$2,'ret-exec-mail','mail','Executing mail','Busy mail body','',now()-interval '400 days','{}','ret2'),
  ($1,(SELECT id FROM file_c),'ret-old-file','local_file','Old file','Keep file','',now()-interval '400 days','{}','ret3'),
  ($1,(SELECT id FROM imp_c),'ret-old-import','ai_conversation','Old import','Keep import','',now()-interval '400 days','{}','ret4')
 RETURNING id,remote_id
 ), busy AS (
 INSERT INTO runs(owner,connection,source,tool,payload,payload_hash,state)
 SELECT $1,$2,id,'email.draft','{}'::jsonb,'ret-busy','executing' FROM s WHERE remote_id='ret-exec-mail'
 )
 SELECT
  (SELECT id FROM s WHERE remote_id='ret-old-mail'),
  (SELECT id FROM s WHERE remote_id='ret-old-file'),
  (SELECT id FROM s WHERE remote_id='ret-old-import'),
  (SELECT id FROM s WHERE remote_id='ret-exec-mail')`, owner.owner, connID).
		Scan(&oldMail, &oldFile, &oldImport, &execMail)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.enforceRetention(ctx, job{owner: owner.owner}); err != nil {
		t.Fatal(err)
	}
	var retained int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM sources WHERE owner=$1 AND id=ANY($2::uuid[])`,
		owner.owner, []string{oldMail, oldFile, oldImport, execMail}).Scan(&retained); err != nil || retained != 3 {
		t.Fatalf("expected 3 retained sources (file, import, executing mail) after retention, got %d (%v)", retained, err)
	}
	var expiredExists bool
	if err := a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=$2)`, owner.owner, oldMail).Scan(&expiredExists); err != nil || expiredExists {
		t.Fatalf("expired mail source survived retention: exists=%v err=%v", expiredExists, err)
	}
}

func TestFileTrustBoundaryHardlinksAndTraversal(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	root := t.TempDir()
	outside := t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", owner.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)
	t.Setenv("CONTINUUM_FILES_ENABLE_WRITES", "1")

	if err := os.MkdirAll(filepath.Join(root, "work"), 0700); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("outside secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "work", "base.txt"), []byte("clean"), 0600); err != nil {
		t.Fatal(err)
	}
	// Hardlink inside root pointing to another file (nlink=2) must be rejected by readActionFile.
	if err := os.Link(filepath.Join(root, "work", "base.txt"), filepath.Join(root, "work", "hardlink.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "work", "symlink.txt")); err != nil {
		t.Fatal(err)
	}
	owner.call("POST", "connections/files/connect", map[string]any{"selected": []string{"work"}}, 200, nil)
	for _, bad := range []string{"../secret.txt", "work/../secret.txt", ".hidden/note.txt"} {
		owner.call("GET", "connections/files/document?path="+bad, nil, 400, nil)
	}
	owner.call("GET", "connections/files/document?path=work/symlink.txt", nil, 409, nil)
	owner.call("GET", "connections/files/document?path=work/hardlink.txt", nil, 409, nil)
}
