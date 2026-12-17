package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecisionResolutionAndCorrectionPropagation(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	ctx := t.Context()

	var mysqlSrc, pgSrc string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'note-mysql','local_file','Atlas DB Note 1','We chose MySQL for storage.','',now()-interval '2 days','{}','h-mysql') RETURNING id`,
		f.user.owner, f.files).Scan(&mysqlSrc))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'note-pg','local_file','Atlas DB Note 2','We chose PostgreSQL for storage.','',now()-interval '1 day','{}','h-pg') RETURNING id`,
		f.user.owner, f.files).Scan(&pgSrc))

	tx, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx.Rollback(ctx)
	f.check(linkImportProject(ctx, tx, f.user.owner, mysqlSrc, "atlas", "confirmed"))
	f.check(linkImportProject(ctx, tx, f.user.owner, pgSrc, "atlas", "confirmed"))
	f.check(storeImportFact(ctx, tx, f.user.owner, mysqlSrc, "fixture", importFact{
		Type: "decision", State: "approved", Topic: "storage", Project: "atlas", Quote: "We chose MySQL for storage.",
	}, "files"))
	f.check(storeImportFact(ctx, tx, f.user.owner, pgSrc, "fixture", importFact{
		Type: "decision", State: "approved", Topic: "storage", Project: "atlas", Quote: "We chose PostgreSQL for storage.",
	}, "files"))
	f.check(tx.Commit(ctx))

	var projectID, mysqlMem, pgMem string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM entities WHERE owner=$1 AND lower(name)='atlas'`, f.user.owner).Scan(&projectID))
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM memories WHERE owner=$1 AND source=$2`, f.user.owner, mysqlSrc).Scan(&mysqlMem))
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM memories WHERE owner=$1 AND source=$2`, f.user.owner, pgSrc).Scan(&pgMem))

	// 1. Seed a cached Home answer citing both competing sources before resolution.
	var modelCalls int
	var secondTurnPrompt string
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "localhost:11434" {
			return f.provider(r)
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			modelCalls++
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			last := req.Messages[len(req.Messages)-1].Content
			switch modelCalls {
			case 1:
				return homeModelResponse(`{"use":"search","query":"Atlas storage"}`), nil
			case 2:
				return homeModelResponse(`{"use":"answer","text":"Unresolved: MySQL and PostgreSQL conflict.","sources":["` + mysqlSrc + `","` + pgSrc + `"]}`), nil
			default:
				secondTurnPrompt = last
				return homeModelResponse(`{"use":"answer","text":"Checked updated storage decision."}`), nil
			}
		default:
			return nil, nil
		}
	})
	first := f.home(homeInput{Thread: "new", Message: "What database did we choose for Atlas storage?"})
	if first.Thread == nil || len(first.Citations) != 2 {
		t.Fatalf("expected 2 cited sources on initial Home turn: %+v", first)
	}

	// 2. Confirm PostgreSQL over MySQL and verify Home cached history drops the stale answer.
	f.user.call("POST", "memory/"+pgMem+"/resolution", map[string]any{"supersede": []string{mysqlMem}}, 200, nil)
	_ = f.home(homeInput{Thread: first.Thread.ID, Message: "Remind me which storage engine won?"})
	if strings.Contains(secondTurnPrompt, "Unresolved: MySQL and PostgreSQL conflict.") {
		t.Fatalf("stale pre-resolution answer leaked into Home model history: %s", secondTurnPrompt)
	}

	// 3. Correct the confirmed PostgreSQL memory statement; owner confirmation and supersession must stay intact.
	var corrected struct {
		ID        string `json:"id"`
		Statement string `json:"statement"`
	}
	f.user.call("PATCH", "memory/"+pgMem, map[string]string{"statement": "We chose PostgreSQL 17 with pgvector for storage."}, 200, &corrected)
	if corrected.ID == "" || corrected.ID == pgMem {
		t.Fatalf("expected replacement memory ID after correction, got %+v", corrected)
	}
	var oldSupersededBy string
	var mysqlResolution, pgResolution, replacementID string
	var ownerConfirmed bool
	f.check(f.a.db.QueryRow(ctx, `SELECT coalesce(superseded_by::text,'') FROM memories WHERE owner=$1 AND id=$2`, f.user.owner, pgMem).Scan(&oldSupersededBy))
	f.check(f.a.db.QueryRow(ctx, `SELECT resolution, coalesce(replacement::text,''), owner_confirmed FROM memory_decisions WHERE owner=$1 AND id=$2`,
		f.user.owner, mysqlMem).Scan(&mysqlResolution, &replacementID, &ownerConfirmed))
	f.check(f.a.db.QueryRow(ctx, `SELECT resolution, owner_confirmed FROM memory_decisions WHERE owner=$1 AND id=$2`,
		f.user.owner, corrected.ID).Scan(&pgResolution, &ownerConfirmed))
	if oldSupersededBy != corrected.ID || mysqlResolution != "superseded" || replacementID != corrected.ID || pgResolution != "current" || !ownerConfirmed {
		t.Fatalf("correction broke decision resolution: oldSupBy=%q mysql=%s/%s pg=%s confirmed=%v",
			oldSupersededBy, mysqlResolution, replacementID, pgResolution, ownerConfirmed)
	}

	// Verify export carries corrected current decision and superseded replacement link.
	var export struct {
		Memories []struct {
			ID, Statement, Resolution, Replacement string
		}
	}
	f.user.call("GET", "projects/"+projectID+"/export", nil, 200, &export)
	var seenPG, seenMySQL bool
	for _, m := range export.Memories {
		if m.ID == corrected.ID && m.Resolution == "current" && strings.Contains(m.Statement, "PostgreSQL 17") {
			seenPG = true
		}
		if m.ID == mysqlMem && m.Resolution == "superseded" && m.Replacement == corrected.ID {
			seenMySQL = true
		}
	}
	if !seenPG || !seenMySQL {
		t.Fatalf("expected export to reflect corrected confirmed & superseded memories: %+v", export.Memories)
	}

	// 4. Shared agent context and search must prioritize owner-confirmed/current decisions over superseded ones.
	var mixedSrc string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'note-mixed','local_file','Atlas DB Mix','We chose PostgreSQL 17 for storage and earlier discussed MySQL for storage.','',now(),'{}','h-mixed') RETURNING id`,
		f.user.owner, f.files).Scan(&mixedSrc))
	txMixed, err := f.a.db.Begin(ctx)
	f.check(err)
	f.check(linkImportProject(ctx, txMixed, f.user.owner, mixedSrc, "atlas", "confirmed"))
	f.check(storeImportFact(ctx, txMixed, f.user.owner, mixedSrc, "fixture", importFact{
		Type: "decision", State: "approved", Topic: "storage", Project: "atlas", Quote: "We chose MySQL for storage.",
	}, "files"))
	// Add an active decision on the same source matching the search query so matched_memory must prefer it over the superseded row.
	f.check(storeImportFact(ctx, txMixed, f.user.owner, mixedSrc, "fixture", importFact{
		Type: "decision", State: "approved", Topic: "vector_index", Project: "atlas", Quote: "We enabled HNSW indexes for PostgreSQL storage.",
	}, "files"))
	f.check(txMixed.Commit(ctx))

	var grant struct{ Token string }
	f.user.call("POST", "projects/"+projectID+"/agent-grants/codex", nil, 201, &grant)
	agentCall := func(path string, target any) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+grant.Token)
		resp := httptest.NewRecorder()
		f.a.routes().ServeHTTP(resp, req)
		if resp.Code != 200 {
			t.Fatalf("GET %s -> %d: %s", path, resp.Code, resp.Body.String())
		}
		f.check(json.NewDecoder(resp.Body).Decode(target))
	}
	var ctxView struct {
		Memories []struct {
			Statement      string `json:"statement"`
			Resolution     string `json:"resolution"`
			OwnerConfirmed bool   `json:"owner_confirmed"`
		} `json:"memories"`
	}
	agentCall("agent-memory?view=context", &ctxView)
	if len(ctxView.Memories) == 0 || !ctxView.Memories[0].OwnerConfirmed || ctxView.Memories[0].Resolution != "current" {
		t.Fatalf("expected owner-confirmed current decision ranked first in agent context: %+v", ctxView.Memories)
	}
	var searchView struct {
		Matches []struct {
			ID            string `json:"id"`
			MatchedMemory string `json:"matched_memory"`
			Decisions     []struct {
				Statement  string `json:"statement"`
				Resolution string `json:"resolution"`
			} `json:"decisions"`
		} `json:"matches"`
	}
	agentCall("agent-memory?view=search&q=storage", &searchView)
	for _, m := range searchView.Matches {
		if m.ID == mixedSrc && strings.Contains(m.MatchedMemory, "MySQL") {
			t.Fatalf("expected agent search matched_memory to skip superseded statement when active decision exists on source: %+v", m)
		}
	}

	// 5. Re-extracting an already explicitly rejected fact_key must inherit supersession instead of reopening conflict.
	var reimportResolution, reimportRepl, pgAfterReimport string
	f.check(f.a.db.QueryRow(ctx, `SELECT d.resolution, coalesce(d.replacement::text,'') FROM memories m JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE m.owner=$1 AND m.source=$2 AND m.fact_topic='storage'`, f.user.owner, mixedSrc).Scan(&reimportResolution, &reimportRepl))
	f.check(f.a.db.QueryRow(ctx, `SELECT resolution FROM memory_decisions WHERE owner=$1 AND id=$2`, f.user.owner, corrected.ID).Scan(&pgAfterReimport))
	if reimportResolution != "superseded" || reimportRepl != corrected.ID || pgAfterReimport != "current" {
		t.Fatalf("expected re-extracted rejected fact to stay superseded under %s: got %s->%s (pg=%s)",
			corrected.ID, reimportResolution, reimportRepl, pgAfterReimport)
	}

	// 6. Undo / restore resolution restores competing decisions to needs_review.
	f.user.call("DELETE", "memory/"+corrected.ID+"/resolution", nil, 200, nil)
	var restoredMySQL, restoredPG string
	f.check(f.a.db.QueryRow(ctx, `SELECT resolution FROM memory_decisions WHERE owner=$1 AND id=$2`, f.user.owner, mysqlMem).Scan(&restoredMySQL))
	f.check(f.a.db.QueryRow(ctx, `SELECT resolution FROM memory_decisions WHERE owner=$1 AND id=$2`, f.user.owner, corrected.ID).Scan(&restoredPG))
	if restoredMySQL != "needs_review" || restoredPG != "needs_review" {
		t.Fatalf("expected restore to return competing decisions to needs_review, got mysql=%s pg=%s", restoredMySQL, restoredPG)
	}

	// 7. Deleting one suppressed fact on a multi-fact source must not hide sibling current decisions in agent search.
	var mixedSuppressedMem string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM memories WHERE owner=$1 AND source=$2 AND fact_topic='storage'`, f.user.owner, mixedSrc).Scan(&mixedSuppressedMem))
	f.user.call("DELETE", "memory/"+mixedSuppressedMem, nil, 200, nil)
	var afterDeleteSearch struct {
		Matches []struct {
			ID        string `json:"id"`
			Decisions []struct {
				Statement string `json:"statement"`
			} `json:"decisions"`
		} `json:"matches"`
	}
	agentCall("agent-memory?view=search&q=storage", &afterDeleteSearch)
	var keptSibling bool
	for _, m := range afterDeleteSearch.Matches {
		if m.ID == mixedSrc {
			for _, d := range m.Decisions {
				if strings.Contains(d.Statement, "HNSW") {
					keptSibling = true
				}
			}
		}
	}
	if !keptSibling {
		t.Fatalf("expected deleting one fact to preserve sibling decisions in agent search: %+v", afterDeleteSearch.Matches)
	}
}
