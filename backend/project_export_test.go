package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestProjectExport(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	ctx := t.Context()
	var project, note, related, obsolete, person, memory, replacement string
	err := a.db.QueryRow(ctx, `WITH p AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), person AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'person','ada','Ada') RETURNING id
 ), c AS (
 INSERT INTO connections(owner,provider,credential,account) VALUES($1,'files','fixture-credential','fixture-account') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,v.key,'local_file',v.key,'private raw source fixture','https://example.test/fixture-signed-url',now(),v.meta::jsonb,'fixture'
 FROM c CROSS JOIN (VALUES
 ('draft','{"FilePath":"Atlas/Draft.md","FileSection":1,"FileNote":{"links":["Next.md","Private.md"],"attachments":["fixture-attachment.pdf"],"properties":{"token":["vault-property-secret"]}},"Session":"fixture-session"}'),
 ('replacement','{"FilePath":"Atlas/Next.md","FileSection":1}'),
 ('outside-project','{"FilePath":"Atlas/Private.md","FileSection":1}'),
 ('removed-fixture','{}')) v(key,meta) RETURNING id,remote_id
 ), links AS (
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,s.id,p.id,'confirmed' FROM s CROSS JOIN p WHERE s.remote_id<>'outside-project'
 UNION ALL SELECT $1,s.id,person.id,'references' FROM s CROSS JOIN person WHERE s.remote_id='draft'
 ), m AS (
 INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_project,fact_topic,fact_type,decision_state,fact_at)
 SELECT $1,s.id,'semantic',v.statement,'extracted',0.75,'fixture',v.key,'atlas','storage','decision',v.state,now()+v.age::interval
 FROM s JOIN (VALUES ('draft','old fixture wording','approved','-2 days'),
 ('replacement','replacement fixture decision','replacement','-1 day')) v(key,statement,state,age) ON v.key=s.remote_id
 RETURNING id,fact_key
 ) SELECT p.id,(SELECT id FROM s WHERE remote_id='draft'),(SELECT id FROM s WHERE remote_id='replacement'),
 (SELECT id FROM s WHERE remote_id='removed-fixture'),person.id,
 (SELECT id FROM m WHERE fact_key='draft'),(SELECT id FROM m WHERE fact_key='replacement') FROM p CROSS JOIN person`, owner.owner).
		Scan(&project, &note, &related, &obsolete, &person, &memory, &replacement)
	if err != nil {
		t.Fatal(err)
	}
	owner.call("PATCH", "memory/"+memory, map[string]string{"statement": "Use the [vetted] storage engine"}, 200, nil)
	owner.call("DELETE", "sources/"+obsolete, nil, 200, nil)
	path := "projects/" + project + "/export"
	other.call("GET", path, nil, 404, nil)
	owner.call("GET", path+"?format=pdf", nil, 400, nil)
	var raw json.RawMessage
	owner.call("GET", path, nil, 200, &raw)
	for _, forbidden := range []string{"old fixture wording", memory, obsolete, "fixture-credential", "fixture-account", "private raw source fixture", "fixture-signed-url", "fixture-session", "vault-property-secret", "fixture-attachment.pdf", "Atlas/Private.md", "outside-project"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("excluded value %q appeared in export", forbidden)
		}
	}
	var export struct {
		Version       int
		Project       struct{ ID, Kind string }
		Sources       []struct{ ID string }
		Entities      []struct{ ID, Kind string }
		Relationships []struct{ Source, Entity, Relationship string }
		NoteLinks     []struct {
			Source        string
			RelatedSource string `json:"related_source"`
		} `json:"note_links"`
		Memories []struct {
			Source, Statement, Provenance, Resolution, Replacement string
			Confidence                                             float64
			FactType                                               string `json:"fact_type"`
		}
	}
	if err := json.Unmarshal(raw, &export); err != nil {
		t.Fatal(err)
	}
	if export.Version != 1 || export.Project.ID != project || export.Project.Kind != "project" || len(export.Sources) != 2 || len(export.Entities) != 2 || len(export.Relationships) != 3 || len(export.NoteLinks) != 1 || len(export.Memories) != 2 {
		t.Fatalf("unexpected project snapshot: %s", raw)
	}
	for _, edge := range export.Relationships {
		if !slices.ContainsFunc(export.Sources, func(s struct{ ID string }) bool { return s.ID == edge.Source }) ||
			(edge.Entity != project && edge.Entity != person) {
			t.Fatalf("dangling relationship: %+v", edge)
		}
	}
	if edge := export.NoteLinks[0]; edge.Source != note || edge.RelatedSource != related {
		t.Fatalf("incorrect note link: %+v", edge)
	}
	for _, fact := range export.Memories {
		if fact.Source == note && (fact.FactType != "decision" || fact.Provenance != "user" || fact.Confidence != 1 || fact.Resolution != "superseded" || fact.Replacement != replacement) {
			t.Fatalf("lost corrected decision or replacement: %+v", fact)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/"+path+"?format=markdown", nil)
	req.AddCookie(&http.Cookie{Name: "continuum_session", Value: owner.cookie})
	response := httptest.NewRecorder()
	owner.handler.ServeHTTP(response, req)
	markdown := response.Body.String()
	_, structured, _ := strings.Cut(markdown, "```json\n")
	if response.Code != 200 || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/markdown") ||
		!strings.Contains(response.Header().Get("Content-Disposition"), project+".md") || !strings.HasPrefix(markdown, "# Atlas\n") ||
		!strings.Contains(markdown, `Use the \[vetted\] storage engine`) || !strings.Contains(markdown, "cannot import it to restore") ||
		!json.Valid([]byte(strings.TrimSuffix(structured, "\n```\n"))) {
		t.Fatalf("invalid Markdown export: %d %+v %s", response.Code, response.Header(), markdown)
	}
	owner.call("DELETE", "memory/"+replacement, nil, 200, nil)
	owner.call("GET", path, nil, 200, &raw)
	if strings.Contains(string(raw), replacement) || strings.Contains(string(raw), "replacement fixture decision") {
		t.Fatalf("deleted decision or replacement ID remained: %s", raw)
	}
	if _, err = a.db.Exec(ctx, `UPDATE memories SET statement=repeat('a',$2) WHERE owner=$1 AND invalidated_at IS NULL`, owner.owner, projectExportBytes); err != nil {
		t.Fatal(err)
	}
	owner.call("GET", path, nil, 413, nil)
	owner.call("GET", path+"?format=markdown", nil, 413, nil)
}
