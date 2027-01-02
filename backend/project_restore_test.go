package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"continuum/internal/memory"
)

func seedExportableProject(t *testing.T, a *app, owner string) (project, draftNote, nextNote, person, oldDecision, replacementDecision, agentHandoff, agentDecision string) {
	t.Helper()
	err := a.db.QueryRow(t.Context(), `WITH p AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), person AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'person','ada','Ada') RETURNING id
 ), c AS (
 INSERT INTO connections(owner,provider,credential,account) VALUES($1,'files','fixture-credential','fixture-account') RETURNING id
 ), ac AS (
 INSERT INTO connections(owner,provider,account,status) VALUES($1,'codex','Codex','paused') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,v.key,'local_file',v.title,'private raw body fixture','https://example.test/signed',now(),v.meta::jsonb,'h-'||v.key
 FROM c CROSS JOIN (VALUES
  ('draft','Draft Note','{"FilePath":"Atlas/Draft.md","FileSection":1,"FileNote":{"links":["Next.md"],"attachments":["secret.pdf"]}}'),
  ('next','Next Note','{"FilePath":"Atlas/Next.md","FileSection":1}')
 ) v(key,title,meta) RETURNING id,remote_id
 ), ag AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,ac.id,v.key,v.kind,v.title,v.summary,'',now(),v.meta::jsonb,'h-'||v.key
 FROM ac CROSS JOIN (VALUES
  ('handoff-1','agent_handoff','Codex handoff','Unverified agent summary','{"Role":"assistant","State":"agent_reported","Handoff":{"summary":"Unverified agent summary"}}'),
  ('decision-1','agent_decision','Codex proposal','Proposed decision summary','{"Role":"assistant","State":"proposed","Handoff":{"summary":"Proposed decision summary"}}')
 ) v(key,kind,title,summary,meta) RETURNING id,remote_id
 ), links AS (
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,s.id,p.id,'confirmed' FROM s CROSS JOIN p
 UNION ALL SELECT $1,s.id,person.id,'references' FROM s CROSS JOIN person WHERE s.remote_id='draft'
 UNION ALL SELECT $1,ag.id,p.id,'agent_reported' FROM ag CROSS JOIN p
 ), m AS (
 INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_project,fact_topic,fact_type,decision_state,fact_at)
 SELECT $1,s.id,'semantic',v.statement,v.prov,v.conf,'fixture',v.key,'atlas','storage','decision',v.state,now()+v.age::interval
 FROM s JOIN (VALUES
  ('draft','Use SQLite initially','observed_statement',0.75,'approved','-2 days'),
  ('next','Use PostgreSQL 17','user',1.0,'replacement','-1 day')
 ) v(key,statement,prov,conf,state,age) ON v.key=s.remote_id
 RETURNING id,fact_key
 ) SELECT p.id,
  (SELECT id FROM s WHERE remote_id='draft'),
  (SELECT id FROM s WHERE remote_id='next'),
  person.id,
  (SELECT id FROM m WHERE fact_key='draft'),
  (SELECT id FROM m WHERE fact_key='next'),
  (SELECT id FROM ag WHERE remote_id='handoff-1'),
  (SELECT id FROM ag WHERE remote_id='decision-1')
 FROM p CROSS JOIN person`, owner).
		Scan(&project, &draftNote, &nextNote, &person, &oldDecision, &replacementDecision, &agentHandoff, &agentDecision)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func postRestoreRaw(t *testing.T, u *testClient, payload []byte) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/projects/restore", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:3000")
	req.AddCookie(&http.Cookie{Name: "continuum_session", Value: u.cookie})
	rec := httptest.NewRecorder()
	u.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func countOwnerRows(t *testing.T, a *app, owner string) (entities, sources, memories, rels, connections int) {
	t.Helper()
	err := a.db.QueryRow(t.Context(), `SELECT
 (SELECT count(*) FROM entities WHERE owner=$1),
 (SELECT count(*) FROM sources WHERE owner=$1),
 (SELECT count(*) FROM memories WHERE owner=$1),
 (SELECT count(*) FROM source_entities WHERE owner=$1),
 (SELECT count(*) FROM connections WHERE owner=$1)`, owner).
		Scan(&entities, &sources, &memories, &rels, &connections)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestProjectRestoreRoundTripAndIdempotency(t *testing.T) {
	a := fixtureApp(t)
	srcOwner, destOwner := register(t, a), register(t, a)
	projectID, _, _, _, _, _, _, _ := seedExportableProject(t, a, srcOwner.owner)

	var rawSnap json.RawMessage
	srcOwner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	// 1. Dry-run preview (default dryRun=true) performs ZERO writes.
	var dryRes memory.ProjectRestoreResult
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot": rawSnap,
	}, 200, &dryRes)
	if !dryRes.Valid || !dryRes.DryRun || dryRes.ConflictMode != "report" {
		t.Fatalf("unexpected dry-run flags: %+v", dryRes)
	}
	if dryRes.Project.Action != "create" || dryRes.Counts.Sources.Create != 4 || dryRes.Counts.Memories.Create != 2 ||
		dryRes.Counts.Entities.Create != 2 || dryRes.Counts.Relationships.Create != 5 || dryRes.Counts.NoteLinks.Create != 1 {
		t.Fatalf("unexpected dry-run counts: %+v", dryRes)
	}
	if len(dryRes.Excluded) == 0 || len(dryRes.Conflicts) != 0 {
		t.Fatalf("expected excluded list and zero conflicts: %+v", dryRes)
	}
	ent, src, mem, rel, conn := countOwnerRows(t, a, destOwner.owner)
	if ent != 0 || src != 0 || mem != 0 || rel != 0 || conn != 0 {
		t.Fatalf("dry-run wrote rows: entities=%d sources=%d memories=%d rels=%d connections=%d", ent, src, mem, rel, conn)
	}

	// 2. Execute restore in report mode (no conflicts for fresh owner).
	var restored memory.ProjectRestoreResult
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "report",
		"dryRun":       false,
	}, 200, &restored)
	if restored.DryRun || restored.Project.Action != "create" {
		t.Fatalf("unexpected restore receipt: %+v", restored)
	}

	// Verify restored sources are bound strictly to internal continuum connection, no external OAuth created.
	var providers []string
	rows, err := a.db.Query(t.Context(), `SELECT provider FROM connections WHERE owner=$1 ORDER BY provider`, destOwner.owner)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		providers = append(providers, p)
	}
	rows.Close()
	if len(providers) != 1 || providers[0] != "continuum" {
		t.Fatalf("expected only internal continuum connection, got %v", providers)
	}

	// Verify raw private bodies were NOT fabricated and agent contributions remain unverified/proposed.
	var nonAgentBodies int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM sources WHERE owner=$1 AND kind NOT IN('agent_handoff','agent_decision') AND body<>''`, destOwner.owner).Scan(&nonAgentBodies); err != nil {
		t.Fatal(err)
	}
	if nonAgentBodies != 0 {
		t.Fatalf("expected empty stub bodies for non-agent sources, got %d non-empty", nonAgentBodies)
	}
	var handoffState, decisionState string
	if err := a.db.QueryRow(t.Context(), `SELECT metadata->>'State' FROM sources WHERE owner=$1 AND kind='agent_handoff'`, destOwner.owner).Scan(&handoffState); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT metadata->>'State' FROM sources WHERE owner=$1 AND kind='agent_decision'`, destOwner.owner).Scan(&decisionState); err != nil {
		t.Fatal(err)
	}
	if handoffState != "agent_reported" || decisionState != "proposed" {
		t.Fatalf("agent states were promoted: handoff=%q decision=%q", handoffState, decisionState)
	}

	// Verify agent_reported relationship was NOT promoted to confirmed.
	var agentRels int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM source_entities WHERE owner=$1 AND relationship='agent_reported'`, destOwner.owner).Scan(&agentRels); err != nil {
		t.Fatal(err)
	}
	if agentRels != 2 {
		t.Fatalf("expected 2 agent_reported relationships preserved, got %d", agentRels)
	}

	// Verify re-export preserves links, provenance, decisions, and replacement chain with remapped IDs.
	var reexport memory.PortableProjectSnapshot
	destOwner.call("GET", "projects/"+restored.Project.TargetID+"/export", nil, 200, &reexport)
	if len(reexport.Sources) != 4 || len(reexport.Memories) != 2 || len(reexport.Entities) != 2 ||
		len(reexport.Relationships) != 5 || len(reexport.NoteLinks) != 1 {
		t.Fatalf("round-trip export lost records: %+v", reexport)
	}
	var seenSuperseded, seenReplacement bool
	for _, m := range reexport.Memories {
		if m.Statement == "Use SQLite initially" {
			seenSuperseded = m.Resolution != nil && *m.Resolution == "superseded" && m.Replacement != nil && *m.Replacement != "" && m.Provenance == "observed_statement"
		}
		if m.Statement == "Use PostgreSQL 17" {
			seenReplacement = m.Provenance == "user" && m.DecisionState == "replacement"
		}
	}
	if !seenSuperseded || !seenReplacement {
		t.Fatalf("round-trip lost decision/provenance/replacement fidelity: %+v", reexport.Memories)
	}

	// 3. Re-importing the exact same snapshot in skip mode is 100% idempotent (0 creates, 0 duplicates).
	beforeEnt, beforeSrc, beforeMem, beforeRel, beforeConn := countOwnerRows(t, a, destOwner.owner)
	var skipRes memory.ProjectRestoreResult
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &skipRes)
	if skipRes.Counts.Sources.Create != 0 || skipRes.Counts.Memories.Create != 0 ||
		skipRes.Counts.Entities.Create != 0 || skipRes.Counts.Relationships.Create != 0 ||
		skipRes.Counts.NoteLinks.Create != 0 {
		t.Fatalf("skip re-import was not idempotent: %+v", skipRes.Counts)
	}
	afterEnt, afterSrc, afterMem, afterRel, afterConn := countOwnerRows(t, a, destOwner.owner)
	if beforeEnt != afterEnt || beforeSrc != afterSrc || beforeMem != afterMem || beforeRel != afterRel || beforeConn != afterConn {
		t.Fatalf("row counts changed on idempotent skip re-import: before=(%d,%d,%d,%d,%d) after=(%d,%d,%d,%d,%d)",
			beforeEnt, beforeSrc, beforeMem, beforeRel, beforeConn, afterEnt, afterSrc, afterMem, afterRel, afterConn)
	}
}

func TestProjectRestoreConflictModes(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	projectID, _, _, _, oldDecision, _, _, _ := seedExportableProject(t, a, owner.owner)

	var rawSnap json.RawMessage
	owner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	// Mutate local decision after export to verify skip mode preserves newer local decisions untouched.
	if _, err := a.db.Exec(t.Context(), `UPDATE memories SET statement='Local newer decision', decision_state='replacement' WHERE owner=$1 AND id=$2`, owner.owner, oldDecision); err != nil {
		t.Fatal(err)
	}

	beforeEnt, beforeSrc, beforeMem, beforeRel, beforeConn := countOwnerRows(t, a, owner.owner)

	// 1. report mode returns 409 with conflict report and ZERO writes.
	var conflictRes memory.ProjectRestoreResult
	owner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "report",
		"dryRun":       false,
	}, 409, &conflictRes)
	if len(conflictRes.Conflicts) == 0 {
		t.Fatalf("expected conflicts in report 409 response: %+v", conflictRes)
	}
	var seenProjConflict, seenSrcConflict, seenMemConflict, seenEntConflict bool
	for _, c := range conflictRes.Conflicts {
		switch c.Type {
		case "project_exists":
			seenProjConflict = true
		case "source_exists":
			seenSrcConflict = true
		case "memory_exists":
			seenMemConflict = true
		case "entity_exists":
			seenEntConflict = true
		}
	}
	if !seenProjConflict || !seenSrcConflict || !seenMemConflict || !seenEntConflict {
		t.Fatalf("missing conflict types: %+v", conflictRes.Conflicts)
	}
	afterEnt, afterSrc, afterMem, afterRel, afterConn := countOwnerRows(t, a, owner.owner)
	if beforeEnt != afterEnt || beforeSrc != afterSrc || beforeMem != afterMem || beforeRel != afterRel || beforeConn != afterConn {
		t.Fatalf("report 409 mutated database")
	}

	// 2. skip mode preserves local modified decision untouched.
	var skipRes memory.ProjectRestoreResult
	owner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &skipRes)
	var stmt, state string
	if err := a.db.QueryRow(t.Context(), `SELECT statement, decision_state FROM memories WHERE owner=$1 AND id=$2`, owner.owner, oldDecision).Scan(&stmt, &state); err != nil {
		t.Fatal(err)
	}
	if stmt != "Local newer decision" || state != "replacement" {
		t.Fatalf("skip mode overwrote local memory: stmt=%q state=%q", stmt, state)
	}

	// 3. new-copy mode mints fresh UUIDs, disambiguates project name, and remaps all FKs cleanly.
	var copyRes memory.ProjectRestoreResult
	owner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "new-copy",
		"dryRun":       false,
	}, 200, &copyRes)
	if copyRes.Project.TargetID == projectID || copyRes.Project.Name != "Atlas (copy)" {
		t.Fatalf("new-copy did not disambiguate project: %+v", copyRes.Project)
	}
	if copyRes.Counts.Sources.Create != 4 || copyRes.Counts.Memories.Create != 2 ||
		copyRes.Counts.Entities.Create != 2 || copyRes.Counts.Relationships.Create != 5 ||
		copyRes.Counts.NoteLinks.Create != 1 {
		t.Fatalf("unexpected new-copy counts: %+v", copyRes.Counts)
	}
	for oldID, newID := range copyRes.IDMap.Sources {
		if oldID == newID {
			t.Fatalf("expected fresh source UUID in new-copy mode for %s", oldID)
		}
	}
	for oldID, newID := range copyRes.IDMap.Memories {
		if oldID == newID {
			t.Fatalf("expected fresh memory UUID in new-copy mode for %s", oldID)
		}
	}
	var copiedExport memory.PortableProjectSnapshot
	owner.call("GET", "projects/"+copyRes.Project.TargetID+"/export", nil, 200, &copiedExport)
	if len(copiedExport.Sources) != 4 || len(copiedExport.Memories) != 2 || len(copiedExport.NoteLinks) != 1 {
		t.Fatalf("copied project export incomplete: %+v", copiedExport)
	}
	// Ensure copied memory replacement points to copied memory ID, never original owner memory ID.
	copiedMemIDs := map[string]bool{}
	for _, m := range copiedExport.Memories {
		copiedMemIDs[m.ID] = true
	}
	for _, m := range copiedExport.Memories {
		if m.Replacement != nil && *m.Replacement != "" && !copiedMemIDs[*m.Replacement] {
			t.Fatalf("copied memory replacement leaked to non-copied ID %s", *m.Replacement)
		}
	}
}

func TestProjectRestoreValidationAndForbiddenFields(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)

	validSnap := func() map[string]any {
		return map[string]any{
			"version":            1,
			"restoration_limits": "v1",
			"project":            map[string]any{"id": "11111111-1111-4111-8111-111111111111", "kind": "project", "name": "Atlas"},
			"sources": []any{
				map[string]any{"id": "22222222-2222-4222-8222-222222222222", "kind": "local_file", "title": "Note A", "provider": "files", "occurred_at": "2026-01-01T00:00:00Z"},
				map[string]any{"id": "33333333-3333-4333-8333-333333333333", "kind": "agent_handoff", "title": "Handoff", "provider": "codex", "agent_state": "agent_reported", "agent_summary": "Summary"},
			},
			"memories": []any{
				map[string]any{"id": "44444444-4444-4444-8444-444444444444", "source": "22222222-2222-4222-8222-222222222222", "category": "semantic", "statement": "Fact A", "provenance": "observed_statement", "confidence": 0.8, "extractor": "test", "created_at": "2026-01-01T00:00:00Z", "fact_type": "decision", "fact_topic": "db", "decision_state": "approved"},
				map[string]any{"id": "55555555-5555-4555-8555-555555555555", "source": "22222222-2222-4222-8222-222222222222", "category": "semantic", "statement": "Fact B", "provenance": "user", "confidence": 1.0, "extractor": "test", "created_at": "2026-01-02T00:00:00Z", "fact_type": "decision", "fact_topic": "db", "decision_state": "replacement"},
			},
			"entities": []any{
				map[string]any{"id": "11111111-1111-4111-8111-111111111111", "kind": "project", "name": "Atlas"},
			},
			"relationships": []any{
				map[string]any{"source": "22222222-2222-4222-8222-222222222222", "entity": "11111111-1111-4111-8111-111111111111", "relationship": "confirmed"},
			},
			"note_links": []any{},
		}
	}

	forbiddenCases := []struct {
		name  string
		field string
		value any
	}{
		{"credential field", "credential", "secret"},
		{"token field", "token", "oauth-tok"},
		{"connections field", "connections", []any{}},
		{"workflows field", "workflows", []any{}},
		{"approvals field", "approvals", []any{}},
		{"execution_history field", "execution_history", []any{}},
		{"raw body field", "body", "raw text"},
	}
	for _, tc := range forbiddenCases {
		t.Run("reject "+tc.name, func(t *testing.T) {
			s := validSnap()
			s[tc.field] = tc.value
			owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
		})
	}

	t.Run("reject forbidden source body", func(t *testing.T) {
		s := validSnap()
		s["sources"].([]any)[0].(map[string]any)["body"] = "leaked raw body"
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject forged verified agent_state", func(t *testing.T) {
		s := validSnap()
		s["sources"].([]any)[1].(map[string]any)["agent_state"] = "verified"
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject invalid UUID", func(t *testing.T) {
		s := validSnap()
		s["project"].(map[string]any)["id"] = "not-a-uuid"
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject dangling memory source ref", func(t *testing.T) {
		s := validSnap()
		s["memories"].([]any)[0].(map[string]any)["source"] = "99999999-9999-4999-8999-999999999999"
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject dangling relationship entity ref", func(t *testing.T) {
		s := validSnap()
		s["relationships"].([]any)[0].(map[string]any)["entity"] = "99999999-9999-4999-8999-999999999999"
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject dangling note_link ref", func(t *testing.T) {
		s := validSnap()
		s["note_links"] = []any{map[string]any{"source": "22222222-2222-4222-8222-222222222222", "related_source": "99999999-9999-4999-8999-999999999999"}}
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject replacement self-cycle", func(t *testing.T) {
		s := validSnap()
		s["memories"].([]any)[0].(map[string]any)["replacement"] = "44444444-4444-4444-8444-444444444444"
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject replacement 2-cycle", func(t *testing.T) {
		s := validSnap()
		s["memories"].([]any)[0].(map[string]any)["replacement"] = "55555555-5555-4555-8555-555555555555"
		s["memories"].([]any)[1].(map[string]any)["replacement"] = "44444444-4444-4444-8444-444444444444"
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject over 1000 records", func(t *testing.T) {
		s := validSnap()
		many := make([]any, 0, 1001)
		for i := range 1001 {
			many = append(many, map[string]any{
				"id":       fmt.Sprintf("aaaaaaaa-aaaa-4aaa-8aaa-%012d", i),
				"kind":     "person",
				"name":     fmt.Sprintf("Person %d", i),
			})
		}
		s["entities"] = many
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s}, 400, nil)
	})

	t.Run("reject over 1 MiB snapshot", func(t *testing.T) {
		s := validSnap()
		s["restoration_limits"] = strings.Repeat("a", (1<<20)+100)
		raw, _ := json.Marshal(map[string]any{"snapshot": s})
		code, _ := postRestoreRaw(t, owner, raw)
		if code != 400 {
			t.Fatalf("expected 400 for oversized snapshot, got %d", code)
		}
	})

	t.Run("keep agent_reported and proposed unconfirmed", func(t *testing.T) {
		s := validSnap()
		s["memories"] = []any{
			map[string]any{
				"id":             "66666666-6666-4666-8666-666666666666",
				"source":         "33333333-3333-4333-8333-333333333333",
				"category":       "semantic",
				"statement":      "Agent reported finding",
				"provenance":     "agent_reported",
				"confidence":     0.6,
				"extractor":      "codex",
				"created_at":     "2026-01-01T00:00:00Z",
				"fact_type":      "decision",
				"fact_topic":     "cache",
				"decision_state": "proposal",
				"resolution":     "proposal",
			},
		}
		var res memory.ProjectRestoreResult
		owner.call("POST", "projects/restore", map[string]any{"snapshot": s, "dryRun": false}, 200, &res)
		var prov, ds, resState string
		if err := a.db.QueryRow(t.Context(), `SELECT m.provenance, m.decision_state, coalesce(d.resolution,'')
 FROM memories m LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE m.owner=$1 AND m.id='66666666-6666-4666-8666-666666666666'`, owner.owner).Scan(&prov, &ds, &resState); err != nil {
			t.Fatal(err)
		}
		if prov != "agent_reported" || ds != "proposal" || resState != "proposal" {
			t.Fatalf("expected unconfirmed agent_reported/proposal, got prov=%q ds=%q res=%q", prov, ds, resState)
		}
	})
}

func TestProjectRestoreOwnerIsolation(t *testing.T) {
	a := fixtureApp(t)
	ownerA, ownerB := register(t, a), register(t, a)
	projectA, _, _, _, _, _, _, _ := seedExportableProject(t, a, ownerA.owner)

	var snapA json.RawMessage
	ownerA.call("GET", "projects/"+projectA+"/export", nil, 200, &snapA)

	beforeEnt, beforeSrc, beforeMem, beforeRel, beforeConn := countOwnerRows(t, a, ownerA.owner)

	// Owner B cannot target Owner A's project.
	ownerB.call("POST", "projects/restore", map[string]any{
		"snapshot":        snapA,
		"targetProjectId": projectA,
		"dryRun":          true,
	}, 404, nil)
	ownerB.call("POST", "projects/restore", map[string]any{
		"snapshot":        snapA,
		"targetProjectId": projectA,
		"dryRun":          false,
	}, 404, nil)

	// Owner B restoring Owner A's snapshot sees zero conflicts (no leakage of Owner A existence)
	// and never mutates Owner A's rows.
	var dryB memory.ProjectRestoreResult
	ownerB.call("POST", "projects/restore", map[string]any{"snapshot": snapA, "dryRun": true}, 200, &dryB)
	if len(dryB.Conflicts) != 0 {
		t.Fatalf("owner B dry-run leaked owner A conflicts: %+v", dryB.Conflicts)
	}
	var resB memory.ProjectRestoreResult
	ownerB.call("POST", "projects/restore", map[string]any{"snapshot": snapA, "dryRun": false}, 200, &resB)
	if resB.Project.TargetID == projectA {
		t.Fatalf("owner B collided with owner A project ID")
	}

	afterEnt, afterSrc, afterMem, afterRel, afterConn := countOwnerRows(t, a, ownerA.owner)
	if beforeEnt != afterEnt || beforeSrc != afterSrc || beforeMem != afterMem || beforeRel != afterRel || beforeConn != afterConn {
		t.Fatalf("owner B restore mutated owner A records")
	}
}

func TestProjectRestoreDoubleNewCopyPreservesNoteLinks(t *testing.T) {
	a := fixtureApp(t)
	srcOwner, destOwner := register(t, a), register(t, a)
	projectID, _, _, _, _, _, _, _ := seedExportableProject(t, a, srcOwner.owner)

	var rawSnap json.RawMessage
	srcOwner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	// Create an empty destination project for Owner B.
	var targetProjectID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','shared-target','Shared Target') RETURNING id::text`, destOwner.owner).Scan(&targetProjectID); err != nil {
		t.Fatal(err)
	}

	// Restore the same snapshot twice into the SAME target project using new-copy.
	var copy1, copy2 memory.ProjectRestoreResult
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot":        rawSnap,
		"targetProjectId": targetProjectID,
		"conflictMode":    "new-copy",
		"dryRun":          false,
	}, 200, &copy1)
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot":        rawSnap,
		"targetProjectId": targetProjectID,
		"conflictMode":    "new-copy",
		"dryRun":          false,
	}, 200, &copy2)

	var reexport memory.PortableProjectSnapshot
	destOwner.call("GET", "projects/"+targetProjectID+"/export", nil, 200, &reexport)
	// Exactly 1 note link per restored copy (2 total), never 4 cross-linked edges.
	if len(reexport.NoteLinks) != 2 {
		t.Fatalf("expected exactly 2 remapped note links (no cross-copy duplication), got %d: %+v", len(reexport.NoteLinks), reexport.NoteLinks)
	}
	copy1Set := map[string]bool{}
	for _, id := range copy1.IDMap.Sources {
		copy1Set[id] = true
	}
	copy2Set := map[string]bool{}
	for _, id := range copy2.IDMap.Sources {
		copy2Set[id] = true
	}
	for _, nl := range reexport.NoteLinks {
		sameCopy := (copy1Set[nl.Source] && copy1Set[nl.RelatedSource]) || (copy2Set[nl.Source] && copy2Set[nl.RelatedSource])
		if !sameCopy {
			t.Fatalf("note link crossed between restored copies: %+v", nl)
		}
	}
}

func TestProjectRestoreAcceptsOrganizationAndPreservesExclusions(t *testing.T) {
	a := fixtureApp(t)
	owner, dest := register(t, a), register(t, a)
	projectID, convSrc, _, _, _, _, _, _ := seedExportableProject(t, a, owner.owner)

	// Attach an organization entity (as produced by storeImportFact) to the exported project.
	var orgID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'organization','acme corp','Acme Corp') RETURNING id::text`, owner.owner).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2::uuid,$3::uuid,'references')`, owner.owner, convSrc, orgID); err != nil {
		t.Fatal(err)
	}

	var rawSnap json.RawMessage
	owner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	// 1. Fresh destination owner can restore snapshots containing organization entities.
	var restored memory.ProjectRestoreResult
	dest.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &restored)
	var orgCount int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM entities WHERE owner=$1 AND kind='organization' AND identifier='acme corp'`, dest.owner).Scan(&orgCount); err != nil || orgCount != 1 {
		t.Fatalf("expected restored organization entity, count=%d err=%v", orgCount, err)
	}

	// 2. Owner removes project assignment via CorrectImportProject -> restore in skip mode must preserve exclusion.
	owner.call("PATCH", "sources/"+convSrc+"/project", map[string]string{"project": ""}, 200, nil)
	var skipRes memory.ProjectRestoreResult
	owner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &skipRes)
	var activeConfirmed int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM source_entities WHERE owner=$1 AND source=$2::uuid AND entity=$3::uuid AND relationship='confirmed'`, owner.owner, convSrc, projectID).Scan(&activeConfirmed); err != nil || activeConfirmed != 0 {
		t.Fatalf("skip restore re-added excluded confirmed project link: count=%d err=%v", activeConfirmed, err)
	}
}

func TestProjectRestoreRespectsSuppressionsAndSearchableRestoredUserNote(t *testing.T) {
	a := fixtureApp(t)
	owner, dest := register(t, a), register(t, a)
	projectID, convSrc, _, _, _, newDecision, _, _ := seedExportableProject(t, a, owner.owner)

	// Add a normal user_note whose unique keyword exists only in its memory statement (not title).
	var noteSrcID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,(SELECT connection FROM sources WHERE owner=$1 AND id=$2::uuid),'note-unique-1','user_note','Project scratchpad','zephyr-body','/?view=memory',now(),'{}','hash-note-1') RETURNING id::text`, owner.owner, convSrc).Scan(&noteSrcID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2::uuid,$3::uuid,'confirmed')`, owner.owner, noteSrcID, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,content_hash)
 VALUES($1,$2::uuid,'semantic','Coordinate the quasar-cutover checklist with SRE','user',1,'manual','quasar-cutover','mem-note-1')`, owner.owner, noteSrcID); err != nil {
		t.Fatal(err)
	}

	var rawSnap json.RawMessage
	owner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	// 1. Forget one memory on an existing unsuppressed source, then skip-restore -> must stay suppressed.
	tx, err := a.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forgetMemoryTx(t.Context(), tx, owner.owner, newDecision); err != nil {
		_ = tx.Rollback(t.Context())
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var skipRes memory.ProjectRestoreResult
	owner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &skipRes)
	var recreated int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM memories WHERE owner=$1 AND source=$2::uuid AND statement='Use PostgreSQL 17' AND invalidated_at IS NULL`, owner.owner, convSrc).Scan(&recreated); err != nil || recreated != 0 {
		t.Fatalf("skip restore recreated suppressed memory: count=%d err=%v", recreated, err)
	}

	// 2. Restore into fresh owner -> restored user_note statement (absent from title) is retrievable via SearchMemory.
	var restored memory.ProjectRestoreResult
	dest.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &restored)
	var searchResp struct {
		Results []struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		} `json:"results"`
	}
	dest.call("POST", "memory/search", map[string]any{"question": "quasar-cutover"}, 200, &searchResp)
	found := false
	for _, r := range searchResp.Results {
		if r.Title == "Project scratchpad" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected restored user_note statement keyword 'quasar-cutover' to be searchable, got %+v", searchResp.Results)
	}
}

func TestProjectRestoreSupersessionDistinctionAndNonUserLexicalSearch(t *testing.T) {
	a := fixtureApp(t)
	owner, dest := register(t, a), register(t, a)
	projectID, convSrc, _, _, oldDecision, newDecision, _, _ := seedExportableProject(t, a, owner.owner)

	// Add a second decision pair where the supersession is inferred (replacement by newer fact_at, owner_superseded_by IS NULL).
	var inferredOld, inferredNew string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at,content_hash)
 VALUES($1,$2::uuid,'semantic','Use RabbitMQ for jobs','observed_statement',0.9,'import','broker-old','decision','broker',$3,'approved','2026-01-01T00:00:00Z','mem-inf-old') RETURNING id::text`, owner.owner, convSrc, projectID).Scan(&inferredOld); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at,content_hash)
 VALUES($1,$2::uuid,'semantic','Use NATS for jobs','observed_statement',0.9,'import','broker-new','decision','broker',$3,'replacement','2026-02-01T00:00:00Z','mem-inf-new') RETURNING id::text`, owner.owner, convSrc, projectID).Scan(&inferredNew); err != nil {
		t.Fatal(err)
	}

	// Mark the seeded oldDecision -> newDecision pair as explicitly owner-superseded.
	if _, err := a.db.Exec(t.Context(), `UPDATE memories SET owner_superseded_by=$3::uuid WHERE owner=$1 AND id=$2::uuid`, owner.owner, oldDecision, newDecision); err != nil {
		t.Fatal(err)
	}

	// Add a non-user observed_statement memory on a local_file whose unique keyword is absent from its title.
	var fileSrcID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,(SELECT connection FROM sources WHERE owner=$1 AND id=$2::uuid),'file-obs-1','local_file','Architecture overview','hidden-body','/?view=memory',now(),'{"FilePath":"docs/arch.md","FileSection":"1"}','hash-file-obs-1') RETURNING id::text`, owner.owner, convSrc).Scan(&fileSrcID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2::uuid,$3::uuid,'confirmed')`, owner.owner, fileSrcID, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,content_hash)
 VALUES($1,$2::uuid,'semantic','Enable cobalt-sharding across EU nodes','observed_statement',0.9,'import','cobalt-sharding','mem-obs-1')`, owner.owner, fileSrcID); err != nil {
		t.Fatal(err)
	}

	var rawSnap json.RawMessage
	owner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	var restored memory.ProjectRestoreResult
	dest.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &restored)

	// 1. Inferred supersession MUST NOT fabricate owner_superseded_by / owner_confirmed.
	var infOwnerSuperseded bool
	var infOwnerConfirmed bool
	if err := a.db.QueryRow(t.Context(), `SELECT m.owner_superseded_by IS NOT NULL, coalesce(d.owner_confirmed,false)
 FROM memories m LEFT JOIN memory_decisions d ON d.owner=m.owner AND d.id=$3::uuid
 WHERE m.owner=$1 AND m.id=$2::uuid`, dest.owner, restored.IDMap.Memories[inferredOld], restored.IDMap.Memories[inferredNew]).Scan(&infOwnerSuperseded, &infOwnerConfirmed); err != nil {
		t.Fatal(err)
	}
	if infOwnerSuperseded || infOwnerConfirmed {
		t.Fatalf("inferred supersession fabricated owner approval: owner_superseded_by=%v owner_confirmed=%v", infOwnerSuperseded, infOwnerConfirmed)
	}

	// 2. Explicit owner supersession MUST remain owner_superseded_by / owner_confirmed.
	var expOwnerSuperseded bool
	var expOwnerConfirmed bool
	if err := a.db.QueryRow(t.Context(), `SELECT m.owner_superseded_by IS NOT NULL, coalesce(d.owner_confirmed,false)
 FROM memories m LEFT JOIN memory_decisions d ON d.owner=m.owner AND d.id=$3::uuid
 WHERE m.owner=$1 AND m.id=$2::uuid`, dest.owner, restored.IDMap.Memories[oldDecision], restored.IDMap.Memories[newDecision]).Scan(&expOwnerSuperseded, &expOwnerConfirmed); err != nil {
		t.Fatal(err)
	}
	if !expOwnerSuperseded || !expOwnerConfirmed {
		t.Fatalf("explicit owner supersession was lost: owner_superseded_by=%v owner_confirmed=%v", expOwnerSuperseded, expOwnerConfirmed)
	}

	// 3. Restored non-user observed_statement keyword absent from title MUST be searchable and not mislabeled as user correction.
	var searchResp struct {
		Results []struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		} `json:"results"`
	}
	dest.call("POST", "memory/search", map[string]any{"question": "cobalt-sharding"}, 200, &searchResp)
	found := false
	for _, r := range searchResp.Results {
		if r.Title == "Architecture overview" {
			found = true
			if strings.Contains(r.Body, "User correction:") {
				t.Fatalf("observed_statement was mislabeled as User correction: %q", r.Body)
			}
			if !strings.Contains(r.Body, "cobalt-sharding") {
				t.Fatalf("expected matching observed_statement in returned body, got %q", r.Body)
			}
			break
		}
	}
	if !found {
		t.Fatalf("expected restored observed_statement keyword 'cobalt-sharding' to be searchable, got %+v", searchResp.Results)
	}
}

func TestProjectRestorePunctuatedFactKeyMatchesSuppression(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	projectID, convSrc, _, _, _, _, _, _ := seedExportableProject(t, a, owner.owner)

	// Insert a memory ending in punctuation using the exact SQL writer normalization (trailing space preserved).
	const stmt = "Use PostgreSQL."
	var punctMemID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,content_hash)
 VALUES($1,$2::uuid,'semantic',$3,'observed_statement',0.9,'import',md5(regexp_replace(lower(btrim($3)),'[[:space:][:punct:]]+',' ','g')),'mem-punct-1') RETURNING id::text`, owner.owner, convSrc, stmt).Scan(&punctMemID); err != nil {
		t.Fatal(err)
	}

	var rawSnap json.RawMessage
	owner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	tx, err := a.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forgetMemoryTx(t.Context(), tx, owner.owner, punctMemID); err != nil {
		_ = tx.Rollback(t.Context())
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	var skipRes memory.ProjectRestoreResult
	owner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &skipRes)

	var recreated int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM memories WHERE owner=$1 AND source=$2::uuid AND statement=$3 AND invalidated_at IS NULL`, owner.owner, convSrc, stmt).Scan(&recreated); err != nil || recreated != 0 {
		t.Fatalf("skip restore recreated forgotten punctuated memory: count=%d err=%v", recreated, err)
	}
}

func TestProjectRestoreCorrectedMemoryFactKeyMatchesSuppression(t *testing.T) {
	a := fixtureApp(t)
	owner, dest := register(t, a), register(t, a)
	projectID, convSrc, _, _, _, _, _, _ := seedExportableProject(t, a, owner.owner)

	// Insert a memory with an original statement and fact_key, then correct it so statement != hash(fact_key).
	const origKey = "orig-fact-key-123"
	var memID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,content_hash)
 VALUES($1,$2::uuid,'semantic','Initial draft statement','observed_statement',0.8,'import',$3,'mem-corr-1') RETURNING id::text`, owner.owner, convSrc, origKey).Scan(&memID); err != nil {
		t.Fatal(err)
	}
	var corrected struct {
		ID      string `json:"id"`
		FactKey string `json:"fact_key"`
	}
	owner.call("PATCH", "memory/"+memID, map[string]string{"statement": "Completely different corrected wording"}, 200, &corrected)
	if corrected.FactKey != origKey {
		t.Fatalf("expected correction to retain fact_key %q, got %q", origKey, corrected.FactKey)
	}

	var rawSnap json.RawMessage
	owner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)
	if !strings.Contains(string(rawSnap), origKey) {
		t.Fatalf("expected exported snapshot to preserve stored fact_key %q", origKey)
	}

	// Restoring into a fresh owner must preserve the retained fact_key on the DB row and on re-export.
	var freshRes memory.ProjectRestoreResult
	dest.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &freshRes)
	var restoredKey string
	if err := a.db.QueryRow(t.Context(), `SELECT fact_key FROM memories WHERE owner=$1 AND id=$2::uuid`, dest.owner, freshRes.IDMap.Memories[corrected.ID]).Scan(&restoredKey); err != nil {
		t.Fatal(err)
	}
	if restoredKey != origKey {
		t.Fatalf("expected restored memory to preserve fact_key %q, got %q", origKey, restoredKey)
	}

	// Forget the corrected memory on the original source while keeping the other seeded memory on convSrc,
	// then restore with skip: the forgotten corrected statement MUST NOT be recreated.
	tx, err := a.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forgetMemoryTx(t.Context(), tx, owner.owner, corrected.ID); err != nil {
		_ = tx.Rollback(t.Context())
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var skipRes memory.ProjectRestoreResult
	owner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &skipRes)
	var recreated int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM memories WHERE owner=$1 AND source=$2::uuid AND statement='Completely different corrected wording' AND invalidated_at IS NULL`, owner.owner, convSrc).Scan(&recreated); err != nil || recreated != 0 {
		t.Fatalf("skip restore recreated forgotten corrected memory: count=%d err=%v", recreated, err)
	}
}

func TestProjectRestoreNoteLinksExposedInNoteAPI(t *testing.T) {
	a := fixtureApp(t)
	srcOwner, destOwner, otherOwner := register(t, a), register(t, a), register(t, a)
	projectID, draftNote, nextNote, _, _, _, _, _ := seedExportableProject(t, a, srcOwner.owner)

	var rawSnap json.RawMessage
	srcOwner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	var restored memory.ProjectRestoreResult
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &restored)

	restoredDraft := restored.IDMap.Sources[draftNote]
	restoredNext := restored.IDMap.Sources[nextNote]

	type noteResp struct {
		Links     []struct{ ID, Path string } `json:"links"`
		Backlinks []struct{ ID, Path string } `json:"backlinks"`
	}
	var draftDetails noteResp
	destOwner.call("GET", "sources/"+restoredDraft+"/note", nil, 200, &draftDetails)
	if len(draftDetails.Links) != 1 || draftDetails.Links[0].ID != restoredNext || draftDetails.Links[0].Path != "Atlas/Next.md" || len(draftDetails.Backlinks) != 0 {
		t.Fatalf("unexpected restored draft note details: %+v", draftDetails)
	}
	var nextDetails noteResp
	destOwner.call("GET", "sources/"+restoredNext+"/note", nil, 200, &nextDetails)
	if len(nextDetails.Links) != 0 || len(nextDetails.Backlinks) != 1 || nextDetails.Backlinks[0].ID != restoredDraft || nextDetails.Backlinks[0].Path != "Atlas/Draft.md" {
		t.Fatalf("unexpected restored next note details: %+v", nextDetails)
	}
	otherOwner.call("GET", "sources/"+restoredDraft+"/note", nil, 404, nil)

	// Deleting the target source hides it from restored outgoing links.
	destOwner.call("DELETE", "sources/"+restoredNext, nil, 200, nil)
	destOwner.call("GET", "sources/"+restoredDraft+"/note", nil, 200, &draftDetails)
	if len(draftDetails.Links) != 0 {
		t.Fatalf("expected deleted restored target to be omitted from links, got %+v", draftDetails.Links)
	}
}

func TestProjectRestoreProviderAttributionAndOlderUserCorrectionEvidence(t *testing.T) {
	a := fixtureApp(t)
	srcOwner, destOwner := register(t, a), register(t, a)
	projectID, convSrc, _, _, _, _, _, _ := seedExportableProject(t, a, srcOwner.owner)

	// Attach a chatgpt connection to convSrc and add two user-corrected non-decision memories.
	var chatgptConn string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO connections(owner,provider,account,status)
 VALUES($1,'chatgpt','ChatGPT','connected') RETURNING id::text`, srcOwner.owner).Scan(&chatgptConn); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `UPDATE sources SET connection=$3::uuid, title='Migration notes' WHERE owner=$1 AND id=$2::uuid`, srcOwner.owner, convSrc, chatgptConn); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,content_hash,created_at)
 VALUES
  ($1,$2::uuid,'semantic','Older user correction about zebra-quorum rollout','user',1.0,'correction','k-older','h-older',now()-interval '2 hours'),
  ($1,$2::uuid,'semantic','Latest user correction about something else','user',1.0,'correction','k-newer','h-newer',now()-interval '1 hour')`,
		srcOwner.owner, convSrc); err != nil {
		t.Fatal(err)
	}

	var rawSnap json.RawMessage
	srcOwner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	var restored memory.ProjectRestoreResult
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot":     rawSnap,
		"conflictMode": "skip",
		"dryRun":       false,
	}, 200, &restored)

	// 1. Provider-filtered retrieval for ChatGPT finds the restored source with provider='chatgpt'.
	var searchResp struct {
		Results []struct {
			Title    string `json:"title"`
			Provider string `json:"provider"`
			Body     string `json:"body"`
		} `json:"results"`
	}
	destOwner.call("POST", "memory/search", map[string]any{"question": "What did ChatGPT say about zebra-quorum?"}, 200, &searchResp)
	found := false
	for _, r := range searchResp.Results {
		if r.Title == "Migration notes" {
			found = true
			if r.Provider != "chatgpt" {
				t.Fatalf("expected restored provider 'chatgpt', got %q", r.Provider)
			}
			if !strings.Contains(r.Body, "zebra-quorum") {
				t.Fatalf("expected older matching restored user correction in body evidence, got %q", r.Body)
			}
			break
		}
	}
	if !found {
		t.Fatalf("expected restored ChatGPT source found by provider-filtered search, got %+v", searchResp.Results)
	}

	// 2. Re-exporting the restored project preserves provider='chatgpt' instead of replacing it with 'continuum'.
	var reExported struct {
		Sources []struct {
			Title    string `json:"title"`
			Provider string `json:"provider"`
		} `json:"sources"`
	}
	destOwner.call("GET", "projects/"+restored.Project.TargetID+"/export", nil, 200, &reExported)
	reFound := false
	for _, s := range reExported.Sources {
		if s.Title == "Migration notes" {
			reFound = true
			if s.Provider != "chatgpt" {
				t.Fatalf("expected re-exported provider 'chatgpt', got %q", s.Provider)
			}
		}
	}
	if !reFound {
		t.Fatalf("expected 'Migration notes' in re-export, got %+v", reExported.Sources)
	}
}

func TestProjectRestorePreservesPerMemoryFactProject(t *testing.T) {
	a := fixtureApp(t)
	srcOwner, destOwner := register(t, a), register(t, a)
	projectID, convSrc, _, _, _, _, _, _ := seedExportableProject(t, a, srcOwner.owner)

	// Add two same-topic decisions on the shared conversation belonging to distinct projects (atlas vs beacon).
	var decAtlas, decBeacon string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_type,fact_topic,fact_project,decision_state,content_hash,created_at)
 VALUES($1,$2::uuid,'semantic','Atlas uses Postgres','observed_statement',0.9,'import','k-atlas-db','decision','database','atlas','approved','h-atlas-db',now()-interval '2 hours')
 RETURNING id::text`, srcOwner.owner, convSrc).Scan(&decAtlas); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_type,fact_topic,fact_project,decision_state,content_hash,created_at)
 VALUES($1,$2::uuid,'semantic','Beacon uses SQLite','observed_statement',0.9,'import','k-beacon-db','decision','database','beacon','approved','h-beacon-db',now()-interval '1 hour')
 RETURNING id::text`, srcOwner.owner, convSrc).Scan(&decBeacon); err != nil {
		t.Fatal(err)
	}

	var rawSnap json.RawMessage
	srcOwner.call("GET", "projects/"+projectID+"/export", nil, 200, &rawSnap)

	// Restore into a renamed target project (atlas-copy): atlas-scoped fact remaps to atlas-copy,
	// while beacon-scoped fact retains 'beacon' so the two decisions never compete in memory_decisions.
	var targetProjectID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas-copy','Atlas Copy') RETURNING id::text`, destOwner.owner).Scan(&targetProjectID); err != nil {
		t.Fatal(err)
	}
	var restored memory.ProjectRestoreResult
	destOwner.call("POST", "projects/restore", map[string]any{
		"snapshot":        rawSnap,
		"conflictMode":    "skip",
		"targetProjectId": targetProjectID,
		"dryRun":          false,
	}, 200, &restored)

	var fpAtlas, fpBeacon string
	if err := a.db.QueryRow(t.Context(), `SELECT fact_project FROM memories WHERE owner=$1 AND id=$2::uuid`, destOwner.owner, restored.IDMap.Memories[decAtlas]).Scan(&fpAtlas); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT fact_project FROM memories WHERE owner=$1 AND id=$2::uuid`, destOwner.owner, restored.IDMap.Memories[decBeacon]).Scan(&fpBeacon); err != nil {
		t.Fatal(err)
	}
	if fpAtlas != "atlas-copy" {
		t.Fatalf("expected atlas-scoped memory to remap to target entity identifier 'atlas-copy', got %q", fpAtlas)
	}
	if fpBeacon != "beacon" {
		t.Fatalf("expected beacon-scoped memory to retain fact_project='beacon', got %q", fpBeacon)
	}
}
