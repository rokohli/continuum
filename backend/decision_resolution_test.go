package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOwnerResolvesDecisionConflictsWithoutLosingEvidence(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	var chosen, displaced, project string
	err := a.db.QueryRow(t.Context(), `WITH p AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), person AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'person','casey','Casey') RETURNING id
 ), c AS (
 INSERT INTO connections(owner,provider) VALUES($1,'files') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,v.name,'local_file',v.name,v.statement,'',now(),'{}',v.name FROM c CROSS JOIN
 (VALUES('PostgreSQL','We decided to use PostgreSQL for the database.'),('MySQL','We decided to use MySQL for the database.')) v(name,statement)
 RETURNING id,remote_id,body
 ), links AS (
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,p.id,'confirmed' FROM s CROSS JOIN p
 UNION ALL SELECT $1,s.id,person.id,'references' FROM s CROSS JOIN person
 ), decisions AS (
 INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_type,fact_topic,fact_project,decision_state)
 SELECT $1,id,'semantic',body,'observed_statement',.75,'fixture',remote_id,'decision','database','atlas','approved' FROM s
 RETURNING id,fact_key
 ) SELECT (SELECT id FROM decisions WHERE fact_key='PostgreSQL'),
 (SELECT id FROM decisions WHERE fact_key='MySQL'),p.id FROM p`, owner.owner).Scan(&chosen, &displaced, &project)
	if err != nil {
		t.Fatal(err)
	}
	path := "memory/" + chosen + "/resolution"
	if _, err := a.db.Exec(t.Context(), `UPDATE memories SET superseded_by=$2 WHERE owner=$1 AND id=$3`, owner.owner, chosen, displaced); err != nil {
		t.Fatal(err)
	}
	owner.call("POST", path, map[string][]string{"supersede": {"invalid"}}, 400, nil)
	owner.call("POST", path, map[string][]string{"supersede": {displaced, displaced}}, 409, nil)
	owner.call("POST", path, map[string][]string{"supersede": {project}}, 409, nil)
	other.call("GET", path, nil, 404, nil)
	other.call("POST", path, map[string][]string{"supersede": {displaced}}, 404, nil)
	var choices []competingDecision
	owner.call("GET", path, nil, 200, &choices)
	if len(choices) != 2 || choices[0].Source == "" || choices[1].Source == "" {
		t.Fatalf("missing source-backed choices: %+v", choices)
	}

	search := func(want string) {
		t.Helper()
		var result struct{ Answer, Status string }
		owner.call("POST", "memory/search", map[string]string{"question": "What database did we decide to use for Atlas?"}, 200, &result)
		if result.Status != want || !strings.Contains(result.Answer, "PostgreSQL") {
			t.Fatalf("search did not reflect decision resolution: %+v", result)
		}
	}
	graph := func(conflict bool) {
		t.Helper()
		var result struct {
			Related []struct {
				Conflict   bool    `json:"evidence_conflict"`
				Confidence float32 `json:"evidence_confidence"`
			}
		}
		owner.call("GET", "entities/"+project+"/related", nil, 200, &result)
		if len(result.Related) != 1 || result.Related[0].Conflict != conflict || result.Related[0].Confidence != .75 {
			t.Fatalf("related entity lost its evidence state: %+v", result)
		}
	}
	reviewQueue := func(client *testClient, count int) {
		t.Helper()
		var queue []struct{ ID, Resolution string }
		client.call("GET", "memory?view=review", nil, 200, &queue)
		if len(queue) != count || count > 0 && (queue[0].Resolution != "needs_review" || queue[0].ID != chosen && queue[0].ID != displaced) {
			t.Fatalf("unexpected review queue: %+v", queue)
		}
	}
	search("conflicting")
	graph(true)
	reviewQueue(owner, 1)
	reviewQueue(other, 0)
	owner.call("POST", path, map[string][]string{"supersede": {displaced}}, 200, nil)
	reviewQueue(owner, 0)
	search("supported")
	graph(false)
	var grant struct{ Token string }
	owner.call("POST", "projects/"+project+"/codex-grant", nil, 201, &grant)
	for _, query := range []string{"view=context", "view=search&q=mysql"} {
		req := httptest.NewRequest(http.MethodGet, "/api/agent-memory?"+query, nil)
		req.Header.Set("Authorization", "Bearer "+grant.Token)
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, req)
		var context struct {
			Memories []struct{ Statement, Resolution string }
			Matches  []struct {
				Decisions []struct{ Statement, Resolution string }
			}
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &context) != nil {
			t.Fatalf("agent project read failed: %d %s", rec.Code, rec.Body)
		}
		found := false
		for _, memory := range context.Memories {
			found = found || strings.Contains(memory.Statement, "MySQL") && memory.Resolution == "superseded"
		}
		for _, match := range context.Matches {
			for _, decision := range match.Decisions {
				found = found || strings.Contains(decision.Statement, "MySQL") && decision.Resolution == "superseded"
			}
		}
		if !found {
			t.Fatalf("agent memory dropped decision status: %s", rec.Body)
		}
	}
	var timeline struct {
		Events []struct {
			Memory, Resolution, Replacement string
			OwnerConfirmed                  bool `json:"owner_confirmed"`
		}
	}
	owner.call("GET", "projects/"+project+"?view=decisions", nil, 200, &timeline)
	if len(timeline.Events) != 2 {
		t.Fatalf("expected both decisions in history: %+v", timeline.Events)
	}
	for _, item := range timeline.Events {
		if item.Memory == chosen && (item.Resolution != "current" || !item.OwnerConfirmed) ||
			item.Memory == displaced && (item.Resolution != "superseded" || item.Replacement != chosen) {
			t.Fatalf("incorrect timeline state: %+v", item)
		}
	}
	owner.call("DELETE", path, nil, 200, nil)
	search("conflicting")
	graph(true)
	var lineage string
	if err := a.db.QueryRow(t.Context(), `SELECT superseded_by FROM memories WHERE owner=$1 AND id=$2`, owner.owner, displaced).Scan(&lineage); err != nil || lineage != chosen {
		t.Fatalf("undo rewrote source revision lineage: %q, %v", lineage, err)
	}
	owner.call("DELETE", path, nil, 409, nil)
}
