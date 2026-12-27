package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"continuum/internal/memory"
)

func TestFileSyncFastStatAndReset(t *testing.T) {
	t.Run("checkpoint stats parsing", func(t *testing.T) {
		hash, mtime, size, hasSize, count := fileCheckpointStats("v2-abc123:1700000000000000000:4096:3")
		if hash != "v2-abc123" || mtime != 1700000000000000000 || size != 4096 || !hasSize || count != 3 {
			t.Fatalf("unexpected parsed checkpoint: hash=%q mtime=%d size=%d hasSize=%v count=%d", hash, mtime, size, hasSize, count)
		}
		// Legacy cursor without byte size falls back cleanly without enabling the stat fast-path.
		hash, mtime, size, hasSize, count = fileCheckpointStats("v2-abc123:1700000000000000000:2")
		if hash != "v2-abc123" || mtime != 1700000000000000000 || size != 0 || hasSize || count != 2 {
			t.Fatalf("unexpected legacy v2 checkpoint: hash=%q mtime=%d size=%d hasSize=%v count=%d", hash, mtime, size, hasSize, count)
		}
		// Explicit reset cursor never activates the stat fast-path.
		hash, _, _, hasSize, count = fileCheckpointStats("reset:4")
		if hash != "reset" || hasSize || count != 4 {
			t.Fatalf("unexpected reset checkpoint: hash=%q hasSize=%v count=%d", hash, hasSize, count)
		}
	})

	a := fixtureApp(t)
	user := register(t, a)
	root := t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", user.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)

	ctx := t.Context()
	pathA := filepath.Join(root, "alpha.md")
	pathB := filepath.Join(root, "beta.md")
	contentA := []byte("# Alpha\nDecided to keep PostgreSQL indexing local.\n")
	contentB := []byte("# Beta\nRetention policy draft one.\n")
	if err := os.WriteFile(pathA, contentA, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, contentB, 0600); err != nil {
		t.Fatal(err)
	}

	connector := filesConnector{}
	initial, err := connector.sync(ctx, connection{Owner: user.owner}, "")
	if err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}
	if len(initial.Sources) != 2 {
		t.Fatalf("expected 2 initial sources, got %d", len(initial.Sources))
	}
	if !strings.HasPrefix(initial.Cursor["alpha.md"], "v2-") {
		t.Fatalf("expected v2 checkpoint prefix for workflow_execution compatibility, got %q", initial.Cursor["alpha.md"])
	}

	// Unchanged files hit the stat fast-path cleanly: zero emitted sources/resets, identical cursors.
	unchanged, err := connector.sync(ctx, connection{Owner: user.owner, Cursor: initial.Cursor}, "")
	if err != nil {
		t.Fatalf("unchanged sync failed: %v", err)
	}
	if len(unchanged.Sources) != 0 || len(unchanged.Reset) != 0 {
		t.Fatalf("expected no emitted sources or resets on unchanged scan, got sources=%d reset=%d", len(unchanged.Sources), len(unchanged.Reset))
	}
	if unchanged.Cursor["alpha.md"] != initial.Cursor["alpha.md"] || unchanged.Cursor["beta.md"] != initial.Cursor["beta.md"] {
		t.Fatalf("expected unchanged cursors to match: got %+v want %+v", unchanged.Cursor, initial.Cursor)
	}

	// Same byte size with modified mtime invalidates the (size, mtime) stat fast-path cleanly.
	updatedMtime := time.Now().Add(5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(pathA, updatedMtime, updatedMtime); err != nil {
		t.Fatal(err)
	}
	afterMtime, err := connector.sync(ctx, connection{Owner: user.owner, Cursor: unchanged.Cursor}, "")
	if err != nil {
		t.Fatalf("mtime update sync failed: %v", err)
	}
	if len(afterMtime.Sources) != 1 || afterMtime.Sources[0].Meta.FilePath != "alpha.md" {
		t.Fatalf("expected modified mtime to invalidate fast-path for alpha.md only, got %+v", afterMtime.Sources)
	}
	if afterMtime.Cursor["alpha.md"] == unchanged.Cursor["alpha.md"] {
		t.Fatalf("expected updated mtime in cursor, still got %q", afterMtime.Cursor["alpha.md"])
	}

	// Same mtime (or normal write) with modified size/content invalidates cleanly too.
	if err := os.WriteFile(pathB, append(contentB, []byte("Updated line.\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	afterSize, err := connector.sync(ctx, connection{Owner: user.owner, Cursor: afterMtime.Cursor}, "")
	if err != nil {
		t.Fatalf("size update sync failed: %v", err)
	}
	if len(afterSize.Sources) != 1 || afterSize.Sources[0].Meta.FilePath != "beta.md" {
		t.Fatalf("expected modified size/content to reindex beta.md only, got %+v", afterSize.Sources)
	}

	// Deleting a file emits a Deleted tombstone source and removes its cursor key.
	if err := os.Remove(pathB); err != nil {
		t.Fatal(err)
	}
	afterDelete, err := connector.sync(ctx, connection{Owner: user.owner, Cursor: afterSize.Cursor}, "")
	if err != nil {
		t.Fatalf("delete sync failed: %v", err)
	}
	if len(afterDelete.Sources) != 1 || !afterDelete.Sources[0].Deleted || afterDelete.Sources[0].ID != fileSectionID("beta.md", 0) {
		t.Fatalf("expected deleted beta.md source tombstone, got %+v", afterDelete.Sources)
	}
	if _, stillHas := afterDelete.Cursor["beta.md"]; stillHas {
		t.Fatalf("expected deleted file removed from cursor: %+v", afterDelete.Cursor)
	}

	// /api/connections/files/reindex rewrites cursors with reset: prefix, forcing re-read of unchanged alpha.md.
	user.call("POST", "connections/files/connect", map[string]any{"selected": []string{"."}}, 200, nil)
	rawCursor, err := json.Marshal(afterDelete.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE connections SET cursor=$2::jsonb, last_sync=now() WHERE owner=$1 AND provider='files'`, user.owner, rawCursor); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "connections/files/reindex", nil, 200, nil)

	var connID string
	var resetCursor map[string]string
	var resetCursorBytes []byte
	if err := a.db.QueryRow(ctx, `SELECT id, cursor FROM connections WHERE owner=$1 AND provider='files'`, user.owner).Scan(&connID, &resetCursorBytes); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(resetCursorBytes, &resetCursor); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(resetCursor["alpha.md"], "reset:") {
		t.Fatalf("expected reindex to mark cursor with reset: prefix, got %q", resetCursor["alpha.md"])
	}
	afterReindex, err := connector.sync(ctx, connection{ID: connID, Owner: user.owner, Cursor: resetCursor}, "")
	if err != nil {
		t.Fatalf("sync after reindex failed: %v", err)
	}
	if len(afterReindex.Sources) != 1 || afterReindex.Sources[0].Meta.FilePath != "alpha.md" {
		t.Fatalf("expected reset cursor to force re-read of alpha.md, got %+v", afterReindex.Sources)
	}
}

func TestSyncConnectionSkipsUnnecessaryEmbed(t *testing.T) {
	a := fixtureApp(t)
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"all-minilm:latest","digest":"sha256:synctest00000000000000000000000000000000000000000000000000000000","size":46000000,"details":{"embedding_length":384,"family":"bert"}}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		default:
			return nil, fmt.Errorf("unexpected HTTP request: %s %s", r.Method, r.URL.Path)
		}
	})
	user := register(t, a)
	cfg := defaults()
	cfg.Inference = "off"
	cfg.EmbeddingModel = "all-minilm:latest"
	user.call("PATCH", "settings", cfg, 200, nil)
	root := t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", user.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)

	docPath := filepath.Join(root, "notes.md")
	if err := os.WriteFile(docPath, []byte("# Sync Check\nFirst version of local notes.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "connections/files/connect", map[string]any{"selected": []string{"."}}, 200, nil)

	ctx := t.Context()
	// 1. First sync (last_sync IS NULL) enqueues an embed job alongside ingesting notes.md.
	if err := a.schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	var activeEmbeds int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE owner=$1 AND kind='embed' AND active`, user.owner).Scan(&activeEmbeds); err != nil {
		t.Fatal(err)
	}
	if activeEmbeds != 1 {
		t.Fatalf("expected initial sync (last_sync IS NULL) to enqueue 1 active embed job, got %d", activeEmbeds)
	}

	// Simulate embed completion and run a second sync on the completely unchanged directory.
	if _, err := a.db.Exec(ctx, `UPDATE jobs SET active=false WHERE owner=$1 AND kind='embed' AND active`, user.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE connections SET next_sync=now()-interval '1 second' WHERE owner=$1 AND provider='files'`, user.owner); err != nil {
		t.Fatal(err)
	}
	if err := a.schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE owner=$1 AND kind='embed' AND active`, user.owner).Scan(&activeEmbeds); err != nil {
		t.Fatal(err)
	}
	if activeEmbeds != 0 {
		t.Fatalf("expected unchanged repeat sync to skip enqueueing embed job, got %d", activeEmbeds)
	}

	// 2. Edit the file so changes exist; repeat sync MUST enqueue an embed job again.
	if err := os.WriteFile(docPath, []byte("# Sync Check\nUpdated version triggers embedding.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE connections SET next_sync=now()-interval '1 second' WHERE owner=$1 AND provider='files'`, user.owner); err != nil {
		t.Fatal(err)
	}
	if err := a.schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE owner=$1 AND kind='embed' AND active`, user.owner).Scan(&activeEmbeds); err != nil {
		t.Fatal(err)
	}
	if activeEmbeds != 1 {
		t.Fatalf("expected modified-file sync to enqueue 1 active embed job, got %d", activeEmbeds)
	}
}

func TestEmbedStatusCacheInvalidation(t *testing.T) {
	a := fixtureApp(t)
	var embedCalls atomic.Int64
	const embedModelName = "all-minilm:latest"
	const embedDigest = "sha256:cacheinval0000000000000000000000000000000000000000000000000000"
	const fullModel = "ollama:" + embedModelName + "@" + embedDigest

	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, fmt.Sprintf(`{"models":[{"name":%q,"digest":%q,"size":46000000,"details":{"embedding_length":384,"family":"bert"}}]}`, embedModelName, embedDigest)), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/embed":
			embedCalls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Input any `json:"input"`
			}
			_ = json.Unmarshal(raw, &req)
			vecs := [][]float32{syntheticScaleVector(1, fmt.Sprint(req.Input))}
			out, _ := json.Marshal(map[string]any{"embeddings": vecs})
			return respond(200, string(out)), nil
		default:
			return nil, fmt.Errorf("unexpected HTTP request: %s %s", r.Method, r.URL.Path)
		}
	})

	userA := register(t, a)
	userB := register(t, a)
	ctx := t.Context()

	cfg := defaults()
	cfg.Inference = "off"
	cfg.EmbeddingModel = embedModelName
	userA.call("PATCH", "settings", cfg, 200, nil)
	userB.call("PATCH", "settings", cfg, 200, nil)

	var connA, connB string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'gmail','a@example.test','connected') RETURNING id`, userA.owner).Scan(&connA); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'gmail','b@example.test','connected') RETURNING id`, userB.owner).Scan(&connB); err != nil {
		t.Fatal(err)
	}
	srcBodyA := "Alpha project architecture note for cache test."
	srcBodyB := "Beta secret project note for isolation check."
	hashA := digest([]byte(srcBodyA))
	hashB := digest([]byte(srcBodyB))
	var sidA1, sidB1 string
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'a-1','email','Alpha One',$3,'/?view=memory',now(),'{}'::jsonb,$4) RETURNING id`, userA.owner, connA, srcBodyA, hashA).Scan(&sidA1); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'b-1','email','Beta One',$3,'/?view=memory',now(),'{}'::jsonb,$4) RETURNING id`, userB.owner, connB, srcBodyB, hashB).Scan(&sidB1); err != nil {
		t.Fatal(err)
	}
	vecStr := vectorString(syntheticScaleVector(1, srcBodyA))
	if _, err := a.db.Exec(ctx, `INSERT INTO embeddings(owner,source,content_hash,model,dimensions,value) VALUES($1,$2,$3,$4,384,$5::vector)`,
		userA.owner, sidA1, hashA, fullModel, vecStr); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO embeddings(owner,source,content_hash,model,dimensions,value) VALUES($1,$2,$3,$4,384,$5::vector)`,
		userB.owner, sidB1, hashB, fullModel, vectorString(syntheticScaleVector(2, srcBodyB))); err != nil {
		t.Fatal(err)
	}

	readRev := func(owner string) int64 {
		t.Helper()
		var rev int64
		if err := a.db.QueryRow(ctx, `SELECT retrieval_revision FROM users WHERE id=$1`, owner).Scan(&rev); err != nil {
			t.Fatal(err)
		}
		return rev
	}
	searchStatus := func(u *testClient, question string) string {
		t.Helper()
		var res struct {
			RetrievalStatus string         `json:"retrieval_status"`
			Results         []searchResult `json:"results"`
		}
		u.call("POST", "memory/search", map[string]any{"question": question}, 200, &res)
		for _, r := range res.Results {
			if u == userB && strings.Contains(r.Title, "Alpha") {
				t.Fatalf("cross-owner cache/search leak into userB: %+v", r)
			}
			if u == userA && strings.Contains(r.Title, "Beta") {
				t.Fatalf("cross-owner cache/search leak into userA: %+v", r)
			}
		}
		return res.RetrievalStatus
	}

	revBInitial := readRev(userB.owner)
	if got := searchStatus(userA, "Alpha project architecture"); got != "hybrid" {
		t.Fatalf("expected initial search status hybrid, got %q", got)
	}
	keyA := memory.EmbedStatusKey{Owner: userA.owner, Model: fullModel, Dim: 384}
	revA1 := readRev(userA.owner)

	store := a.embedStatusStore()
	store.Mu.RLock()
	entry1, ok := store.Entries[keyA]
	_, bCached := store.Entries[memory.EmbedStatusKey{Owner: userB.owner, Model: fullModel, Dim: 384}]
	store.Mu.RUnlock()
	if !ok || entry1.Revision != revA1 || entry1.TotalEmbeddable != 1 || entry1.Matched != 1 {
		t.Fatalf("expected cached status entry at rev=%d (1/1), got ok=%v entry=%+v", revA1, ok, entry1)
	}
	if bCached {
		t.Fatal("userA search populated userB cache key")
	}

	// Second identical search hits cache without changing revision or status.
	if got := searchStatus(userA, "Alpha project architecture"); got != "hybrid" {
		t.Fatalf("expected cached repeat search status hybrid, got %q", got)
	}
	if readRev(userA.owner) != revA1 {
		t.Fatalf("read-only search unexpectedly bumped userA revision")
	}

	// Adding an unembedded source bumps userA revision ONLY and flips status to partial immediately.
	srcBodyA2 := "Alpha follow-up unembedded source."
	hashA2 := digest([]byte(srcBodyA2))
	var sidA2 string
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'a-2','email','Alpha Two',$3,'/?view=memory',now(),'{}'::jsonb,$4) RETURNING id`, userA.owner, connA, srcBodyA2, hashA2).Scan(&sidA2); err != nil {
		t.Fatal(err)
	}
	revA2 := readRev(userA.owner)
	if revA2 <= revA1 {
		t.Fatalf("expected source insert trigger to bump userA revision (%d -> %d)", revA1, revA2)
	}
	if readRev(userB.owner) != revBInitial {
		t.Fatalf("userA source insert modified unrelated userB revision")
	}
	if got := searchStatus(userA, "Alpha project architecture"); got != "partial" {
		t.Fatalf("expected cache invalidation on new source to report partial, got %q", got)
	}

	// Active embed job bumps revision -> reports rebuilding immediately.
	var jobID string
	if err := a.db.QueryRow(ctx, `INSERT INTO jobs(owner,kind,target,active) VALUES($1,'embed',$2,true) RETURNING id`, userA.owner, connA).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	revA3 := readRev(userA.owner)
	if revA3 <= revA2 {
		t.Fatalf("expected job insert trigger to bump revision (%d -> %d)", revA2, revA3)
	}
	if got := searchStatus(userA, "Alpha project architecture"); got != "rebuilding" {
		t.Fatalf("expected active embed job to report rebuilding, got %q", got)
	}

	// Completing embed job and storing missing embedding bumps revisions -> restores hybrid immediately.
	if _, err := a.db.Exec(ctx, `UPDATE jobs SET active=false WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO embeddings(owner,source,content_hash,model,dimensions,value) VALUES($1,$2,$3,$4,384,$5::vector)`,
		userA.owner, sidA2, hashA2, fullModel, vectorString(syntheticScaleVector(1, srcBodyA2))); err != nil {
		t.Fatal(err)
	}
	revA4 := readRev(userA.owner)
	if revA4 <= revA3 {
		t.Fatalf("expected embeddings/jobs triggers to bump revision (%d -> %d)", revA3, revA4)
	}
	if got := searchStatus(userA, "Alpha project architecture"); got != "hybrid" {
		t.Fatalf("expected completed embedding to restore hybrid immediately, got %q", got)
	}

	// Suppressing a memory source bumps revision too without affecting userB.
	if _, err := a.db.Exec(ctx, `INSERT INTO memory_suppressions(owner,source) VALUES($1,$2)`, userA.owner, sidA2); err != nil {
		t.Fatal(err)
	}
	revA5 := readRev(userA.owner)
	if revA5 <= revA4 {
		t.Fatalf("expected memory_suppressions trigger to bump revision (%d -> %d)", revA4, revA5)
	}

	// Credential, next_sync, and error updates do not alter embeddability and must not bump revision.
	if _, err := a.db.Exec(ctx, `UPDATE connections SET credential=$2,next_sync=now(),error='transient' WHERE id=$1`, connA, []byte("sealed-token")); err != nil {
		t.Fatal(err)
	}
	if revAfterCred := readRev(userA.owner); revAfterCred != revA5 {
		t.Fatalf("credential/sync metadata update unexpectedly bumped revision (%d -> %d)", revA5, revAfterCred)
	}

	// Pausing connection bumps revision too -> 0 embeddable connected sources.
	if _, err := a.db.Exec(ctx, `UPDATE connections SET status='paused' WHERE id=$1`, connA); err != nil {
		t.Fatal(err)
	}
	revA6 := readRev(userA.owner)
	if revA6 <= revA5 {
		t.Fatalf("expected connection status change trigger to bump revision (%d -> %d)", revA5, revA6)
	}
	if got := searchStatus(userB, "Beta secret project"); got != "hybrid" {
		t.Fatalf("expected userB retrieval unaffected by userA mutations, got %q", got)
	}
	if embedCalls.Load() == 0 {
		t.Fatal("expected query embeddings to be requested during hybrid search checks")
	}
}

func TestSearchPreservesFactDateWindowForDatedAndLocalSources(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()

	var filesConn, chatConn string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status,config) VALUES($1,'files','local','connected','{"hostSync":true}') RETURNING id`, user.owner).Scan(&filesConn); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'chatgpt','import','import') RETURNING id`, user.owner).Scan(&chatConn); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	factDay := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	outsideDay := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	var localNoteID, datedChatID, outsideLocalID string
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'local-dec-19','local_file','Decision Log','2026-12-19: We decided to use MySQL for billing ledger.', '/?view=memory', $3, '{"FilePath":"decisions.md"}'::jsonb, 'h-local-19') RETURNING id`,
		user.owner, filesConn, now).Scan(&localNoteID); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'chat-dec-19','ai_conversation','Dated Chat Summary','2026-12-19: We decided to use MySQL for billing ledger.', '/?view=memory', $3, '{"Role":"user","Created":"2026-12-27T12:00:00Z"}'::jsonb, 'h-chat-19') RETURNING id`,
		user.owner, chatConn, now).Scan(&datedChatID); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'local-outside','local_file','Older Note','2026-12-10: We used MySQL in staging.', '/?view=memory', $3, '{"FilePath":"old.md"}'::jsonb, 'h-local-10') RETURNING id`,
		user.owner, filesConn, now).Scan(&outsideLocalID); err != nil {
		t.Fatal(err)
	}

	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := storeImportFact(ctx, tx, user.owner, localNoteID, "rules/import-1", importFact{
		Type: "decision", Quote: "2026-12-19: We decided to use MySQL for billing ledger.", Project: "billing", Topic: "database", State: "approved",
	}, "files"); err != nil {
		t.Fatal(err)
	}
	if err := storeImportFact(ctx, tx, user.owner, datedChatID, "rules/import-1", importFact{
		Type: "decision", Quote: "2026-12-19: We decided to use MySQL for billing ledger.", Project: "billing", Topic: "database", State: "approved",
	}, "import"); err != nil {
		t.Fatal(err)
	}
	if err := storeImportFact(ctx, tx, user.owner, outsideLocalID, "rules/import-1", importFact{
		Type: "decision", Quote: "2026-12-10: We used MySQL in staging.", Project: "billing", Topic: "database", State: "approved",
	}, "files"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify stored fact_at matches the extracted dates even though source.occurred_at is today.
	var storedLocalFactAt time.Time
	if err := a.db.QueryRow(ctx, `SELECT fact_at FROM memories WHERE owner=$1 AND source=$2`, user.owner, localNoteID).Scan(&storedLocalFactAt); err != nil {
		t.Fatal(err)
	}
	if !storedLocalFactAt.Equal(factDay) {
		t.Fatalf("expected local note fact_at=%s, got %s", factDay, storedLocalFactAt)
	}
	_ = outsideDay

	windowEnd := factDay.AddDate(0, 0, 1)
	for _, question := range []string{"MySQL", "What did we decide about MySQL?"} {
		var res struct {
			Results []searchResult `json:"results"`
		}
		user.call("POST", "memory/search", map[string]any{
			"question": question,
			"from":     factDay.Format(time.RFC3339),
			"to":       windowEnd.Format(time.RFC3339),
		}, 200, &res)
		gotIDs := map[string]bool{}
		for _, r := range res.Results {
			gotIDs[r.ID] = true
		}
		if !gotIDs[localNoteID] || !gotIDs[datedChatID] {
			t.Fatalf("query %q missed dated/local fact-date matches in window: gotIDs=%v results=%+v", question, gotIDs, res.Results)
		}
		if gotIDs[outsideLocalID] {
			t.Fatalf("query %q unexpectedly included out-of-window source %s", question, outsideLocalID)
		}
	}
}

func TestEmbedFinishJobAndSettingsLockOrdering(t *testing.T) {
	a := fixtureApp(t)
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[
				{"name":"embed-a:latest","digest":"1111111111111111111111111111111111111111","capabilities":["embedding"],"details":{"embedding_length":4}},
				{"name":"embed-b:latest","digest":"2222222222222222222222222222222222222222","capabilities":["embedding"],"details":{"embedding_length":4}}
			]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		default:
			return respond(404, `{}`), nil
		}
	})
	user := register(t, a)
	ctx := t.Context()

	var connID string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'gmail','lock@example.test','connected') RETURNING id`, user.owner).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'lock-1','mail','Lock Check','Concurrent embed finish and settings update','/?view=memory',now(),'{}'::jsonb,'h-lock-1')`,
		user.owner, connID); err != nil {
		t.Fatal(err)
	}

	const iterations = 25
	for i := range iterations {
		// Ensure an active leased embed job exists for finishJob to complete or retry.
		tx, err := a.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := enqueueConnectionEmbedJobTx(ctx, tx, user.owner, connID); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		var j job
		if err := a.db.QueryRow(ctx, `UPDATE jobs SET lease_token=gen_random_uuid(), lease_until=now()+interval '30 seconds', attempts=attempts+1
 WHERE owner=$1 AND kind='embed' AND target=$2 AND active
 RETURNING id,owner,kind,target,lease_token,attempts,generation`,
			user.owner, connID).Scan(&j.id, &j.owner, &j.kind, &j.target, &j.lease, &j.attempt, &j.generation); err != nil {
			t.Fatal(err)
		}

		model := "embed-a"
		if i%2 == 1 {
			model = "embed-b"
		}
		if i%5 == 4 {
			model = ""
		}

		var wg sync.WaitGroup
		errCh := make(chan error, 2)
		startGate := make(chan struct{})

		wg.Add(2)
		go func() {
			defer wg.Done()
			<-startGate
			if err := a.finishJob(ctx, j, nil); err != nil {
				errCh <- fmt.Errorf("finishJob iter %d: %w", i, err)
			}
		}()
		go func() {
			defer wg.Done()
			<-startGate
			cfg := defaults()
			cfg.Inference = "off"
			cfg.EmbeddingModel = model
			body, _ := json.Marshal(map[string]any{
				"timezone":       cfg.Timezone,
				"inference":      cfg.Inference,
				"embeddingModel": cfg.EmbeddingModel,
				"retentionDays":  cfg.RetentionDays,
				"syncMinutes":    cfg.SyncMinutes,
				"dailyCents":     cfg.DailyCents,
				"codingProvider": cfg.CodingProvider,
				"codingMinutes":  cfg.CodingMinutes,
				"approvalPolicy": cfg.ApprovalPolicy,
				"reindex":        model != "",
			})
			req, _ := http.NewRequest("PATCH", "/api/settings", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:3000")
			req.AddCookie(&http.Cookie{Name: "continuum_session", Value: user.cookie})
			rec := httptest.NewRecorder()
			user.handler.ServeHTTP(rec, req)
			if rec.Code != 200 {
				errCh <- fmt.Errorf("PATCH settings iter %d: status=%d body=%s", i, rec.Code, rec.Body.String())
			}
		}()
		close(startGate)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}
	}
}

func TestOAuthTokenRefreshAndSettingsLockOrdering(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()

	const account = "oauth-lock@example.test"
	expiredPayload, _ := json.Marshal(token{
		Access:  "expired-access",
		Refresh: "refresh-token-1",
		Scopes:  gmailRead,
		Expiry:  time.Now().Add(-5 * time.Minute),
	})
	sealedExpired := a.seal(expiredPayload, user.owner+":gmail")

	var connID string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,credential,scopes,status)
 VALUES($1,'gmail',$2,$3,$4,'connected') RETURNING id`,
		user.owner, account, sealedExpired, gmailRead).Scan(&connID); err != nil {
		t.Fatal(err)
	}

	var tokenCalls atomic.Int64
	var overlapArmed atomic.Bool
	refreshHoldingConn := make(chan struct{})
	var closeHolding sync.Once

	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "oauth2.googleapis.com" && r.URL.Path == "/token" {
			n := tokenCalls.Add(1)
			if overlapArmed.Load() {
				closeHolding.Do(func() { close(refreshHoldingConn) })
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					var waiting bool
					if err := a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE NOT granted)`).Scan(&waiting); err == nil && waiting {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			out, _ := json.Marshal(map[string]any{
				"access_token": fmt.Sprintf("fresh-access-%d", n),
				"expires_in":   3600,
				"scope":        gmailRead,
			})
			return respond(200, string(out)), nil
		}
		return respond(404, `{}`), nil
	})

	runSettingsPatch := func(syncMinutes int) error {
		cfg := defaults()
		cfg.Inference = "off"
		cfg.SyncMinutes = syncMinutes
		body, _ := json.Marshal(cfg)
		req, _ := http.NewRequest("PATCH", "/api/settings", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:3000")
		req.AddCookie(&http.Cookie{Name: "continuum_session", Value: user.cookie})
		rec := httptest.NewRecorder()
		user.handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			return fmt.Errorf("PATCH settings status=%d body=%s", rec.Code, rec.Body.String())
		}
		return nil
	}

	// Deterministic overlap: access holds connections FOR UPDATE across token exchange while settings holds lockOwner and waits on connections.
	overlapArmed.Store(true)
	c := connection{
		ID:         connID,
		Owner:      user.owner,
		Provider:   "gmail",
		Account:    account,
		Status:     "connected",
		Scopes:     gmailRead,
		Credential: sealedExpired,
	}
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		tok, err := a.access(ctx, c)
		if err != nil {
			errCh <- fmt.Errorf("deterministic access: %w", err)
			return
		}
		if !strings.HasPrefix(tok, "fresh-access-") {
			errCh <- fmt.Errorf("unexpected refreshed access token: %q", tok)
		}
	}()
	go func() {
		defer wg.Done()
		<-refreshHoldingConn
		if err := runSettingsPatch(15); err != nil {
			errCh <- fmt.Errorf("deterministic settings: %w", err)
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	overlapArmed.Store(false)

	// Repeated concurrent stress iterations between OAuth token refresh and settings updates.
	const iterations = 25
	for i := range iterations {
		if _, err := a.db.Exec(ctx, `UPDATE connections SET credential=$3 WHERE owner=$1 AND id=$2`, user.owner, connID, sealedExpired); err != nil {
			t.Fatal(err)
		}
		c.Credential = sealedExpired
		wg = sync.WaitGroup{}
		iterErr := make(chan error, 2)
		startGate := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-startGate
			tok, err := a.access(ctx, c)
			if err != nil {
				iterErr <- fmt.Errorf("access iter %d: %w", i, err)
				return
			}
			if !strings.HasPrefix(tok, "fresh-access-") {
				iterErr <- fmt.Errorf("access iter %d unexpected token %q", i, tok)
			}
		}()
		go func() {
			defer wg.Done()
			<-startGate
			if err := runSettingsPatch(10 + (i % 10)); err != nil {
				iterErr <- fmt.Errorf("settings iter %d: %w", i, err)
			}
		}()
		close(startGate)
		wg.Wait()
		close(iterErr)
		for err := range iterErr {
			t.Fatal(err)
		}
	}
}
