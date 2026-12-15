package main

import "testing"

func TestProjectTimelineFiltersBeforePagination(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	var project, source string
	err := a.db.QueryRow(t.Context(), `WITH p AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), person AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'person','ava','Ava') RETURNING id
 ), c AS (
 INSERT INTO connections(owner,provider) VALUES($1,'github') RETURNING id
 ), docs AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,n::text,'issue','Project evidence '||n,'','',now()+n*interval '1 day',
 CASE WHEN n=0 THEN '{"FileNote":{"properties":{"objective":["Complete the verified cutover"]}}}'::jsonb ELSE '{}'::jsonb END,n::text
 FROM c CROSS JOIN generate_series(0,52) AS n RETURNING id,remote_id
 ), attached AS (
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,docs.id,p.id,'confirmed' FROM docs CROSS JOIN p
 UNION ALL SELECT $1,docs.id,person.id,'references' FROM docs CROSS JOIN person WHERE docs.remote_id='0'
 ), memories_added AS (
 INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_type,fact_key)
 SELECT $1,docs.id,'semantic',v.statement,'user',1,'manual',v.kind,v.kind FROM docs
 CROSS JOIN (VALUES ('Adopt the revised plan','decision'),('Keep the earlier notes','event')) AS v(statement,kind)
 WHERE docs.remote_id='0'
 ) SELECT p.id,docs.id FROM p CROSS JOIN docs WHERE docs.remote_id='0'`, owner.owner).Scan(&project, &source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_type,fact_key,fact_at,invalidated_at)
 SELECT $1,$2,'semantic',statement,'user',1,'manual','event',statement,now(),
 CASE WHEN statement='Blocker: obsolete' THEN now() END
 FROM (VALUES ('Status: cutover scheduled'),('Blocker: approval outstanding'),('Blocker: obsolete')) notes(statement)`, owner.owner, source); err != nil {
		t.Fatal(err)
	}
	path := "projects/" + project
	if _, err := a.db.Exec(t.Context(), `INSERT INTO tasks(owner,project,title,status,updated_at)
 SELECT $1::uuid,'atlas','Completed '||n,'completed',now() FROM generate_series(1,30) n
 UNION ALL SELECT $1,'atlas','Old open commitment','open',now()-interval '8 days'
 UNION ALL SELECT $1,'atlas','Old blocked commitment','blocked',now()-interval '9 days'
 UNION ALL SELECT $1,'other','Unrelated blocker','blocked',now()`, owner.owner); err != nil {
		t.Fatal(err)
	}
	type result struct {
		KnownStatus  string `json:"known_status"`
		StatusSource string `json:"status_source"`
		Events       []struct {
			Source, Statement string
			AgentState        string `json:"agent_state"`
		}
		Objectives, Blockers []struct{ Source, Statement string }
		Related              []struct{ Source, Name, Kind, Relationship string }
		Tasks                []struct{ Title, Status string }
	}
	var timeline result
	owner.call("GET", path, nil, 200, &timeline)
	if len(timeline.Events) != 50 {
		t.Fatalf("expected original timeline page size: %d", len(timeline.Events))
	}
	if len(timeline.Tasks) != 25 || timeline.Tasks[0].Title != "Old blocked commitment" || timeline.Tasks[1].Title != "Old open commitment" {
		t.Fatalf("recent completed work crowded out project commitments: %+v", timeline.Tasks)
	}
	if len(timeline.Objectives) != 1 || timeline.Objectives[0].Source != source ||
		len(timeline.Related) != 1 || timeline.Related[0].Source != source || timeline.Related[0].Relationship != "references" {
		t.Fatalf("project overview lost supporting references: %+v", timeline)
	}
	if timeline.KnownStatus != "Status: cutover scheduled" || timeline.StatusSource != source || len(timeline.Blockers) != 1 ||
		timeline.Blockers[0].Statement != "Blocker: approval outstanding" || timeline.Blockers[0].Source != source {
		t.Fatalf("project overview lost current status or blocker provenance: %+v", timeline)
	}
	owner.call("GET", path+"?view=decisions", nil, 200, &timeline)
	if len(timeline.Events) != 1 || timeline.Events[0].Source != source || timeline.Events[0].Statement != "Adopt the revised plan" {
		t.Fatalf("older decision was lost behind unrelated entries: %+v", timeline.Events)
	}
	owner.call("GET", path+"?view=sources&offset=50", nil, 200, &timeline)
	if len(timeline.Events) != 3 || timeline.Events[2].Source != source {
		t.Fatalf("source pagination included repeated memories: %+v", timeline.Events)
	}
	owner.call("GET", path+"?view=files&offset=50", nil, 200, &timeline)
	if len(timeline.Events) != 3 || timeline.Events[2].Source != source {
		t.Fatalf("file and repository pagination lost older items: %+v", timeline.Events)
	}
	if _, err := a.db.Exec(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider) VALUES($1,'codex') RETURNING id
 ), reports AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,state,'agent_handoff',state,'','',now()-interval '1 day',jsonb_build_object('State',state),state
 FROM c CROSS JOIN (VALUES ('agent_reported'),('verified')) r(state) RETURNING id
 )
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,id,$2,'confirmed' FROM reports`, owner.owner, project); err != nil {
		t.Fatal(err)
	}
	owner.call("GET", path+"?view=agents", nil, 200, &timeline)
	if len(timeline.Events) != 2 {
		t.Fatalf("agent contributions were mixed with other sources: %+v", timeline.Events)
	}
	owner.call("GET", path+"?view=agent-review", nil, 200, &timeline)
	if len(timeline.Events) != 1 || timeline.Events[0].AgentState != "agent_reported" {
		t.Fatalf("agent review did not isolate pending work: %+v", timeline.Events)
	}
	for _, view := range []string{"decisions", "files", "agents", "agent-review"} {
		other.call("GET", path+"?view="+view, nil, 404, nil)
	}
}

func TestProjectRelatedEntityFiltersBeforeCap(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	var project, evidence string
	err := a.db.QueryRow(t.Context(), `WITH p AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), people AS (
 INSERT INTO entities(owner,kind,identifier,name)
 SELECT $1,'person','person-'||n,'Person '||n FROM generate_series(1,13) n RETURNING id
 ), repo AS (
 INSERT INTO entities(id,owner,kind,identifier,name)
 VALUES('ffffffff-ffff-4fff-8fff-ffffffffffff',$1,'repository','forge','Forge') RETURNING id
 ), c AS (
 INSERT INTO connections(owner,provider) VALUES($1,'github') RETURNING id
 ), docs AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,n::text,'issue','Fixture '||n,'','',now()+n*interval '1 day','{}',n::text
 FROM c CROSS JOIN generate_series(1,2) n RETURNING id,remote_id
 ), attached AS (
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,docs.id,p.id,'confirmed' FROM docs CROSS JOIN p
 UNION ALL SELECT $1,docs.id,people.id,'references' FROM docs CROSS JOIN people WHERE docs.remote_id='2'
 UNION ALL SELECT $1,docs.id,repo.id,CASE WHEN docs.remote_id='1' THEN 'import' ELSE 'references' END FROM docs CROSS JOIN repo
 ) SELECT p.id,docs.id FROM p CROSS JOIN docs WHERE docs.remote_id='1'`, owner.owner).Scan(&project, &evidence)
	if err != nil {
		t.Fatal(err)
	}
	path := "projects/" + project
	var timeline struct {
		Related []struct{ Source, Name, Kind, Relationship string }
	}
	owner.call("GET", path, nil, 200, &timeline)
	if len(timeline.Related) != 12 {
		t.Fatalf("unexpected default graph size: %d", len(timeline.Related))
	}
	for _, entity := range timeline.Related {
		if entity.Kind != "person" {
			t.Fatalf("expected the repository to fall beyond the cap: %+v", entity)
		}
	}
	owner.call("GET", path+"?entity_query=forGe", nil, 200, &timeline)
	if len(timeline.Related) != 1 || timeline.Related[0].Name != "Forge" {
		t.Fatalf("search did not find the repository beyond the default graph cap: %+v", timeline.Related)
	}
	owner.call("GET", path+"?entity_kind=repository&relationship=import", nil, 200, &timeline)
	if len(timeline.Related) != 1 || timeline.Related[0].Name != "Forge" ||
		timeline.Related[0].Relationship != "import" || timeline.Related[0].Source != evidence {
		t.Fatalf("filter lost the older matching project relationship and evidence: %+v", timeline.Related)
	}
	owner.call("GET", path+"?entity_kind=person&relationship=import", nil, 200, &timeline)
	if len(timeline.Related) != 0 {
		t.Fatalf("combined filters included unrelated entity types: %+v", timeline.Related)
	}
	owner.call("GET", path+"?relationship=excluded", nil, 400, nil)
	other.call("GET", path+"?entity_kind=repository&relationship=import", nil, 404, nil)

	relatedPath := "entities/" + project + "/related"
	var nearby struct {
		Name, Kind string
		HasMore    bool `json:"has_more"`
		Related    []struct{ ID, Source, Name, Kind string }
	}
	owner.call("GET", relatedPath, nil, 200, &nearby)
	if nearby.Name != "Atlas" || nearby.Kind != "project" || !nearby.HasMore || len(nearby.Related) != 12 {
		t.Fatalf("unexpected first relationship page: %+v", nearby)
	}
	seen := make(map[string]bool)
	for _, item := range nearby.Related {
		seen[item.ID] = true
	}
	person := nearby.Related[0]
	owner.call("GET", relatedPath+"?offset=12", nil, 200, &nearby)
	if nearby.HasMore || len(nearby.Related) != 2 || nearby.Related[1].Name != "Forge" {
		t.Fatalf("unexpected last relationship page: %+v", nearby)
	}
	for _, item := range nearby.Related {
		if seen[item.ID] {
			t.Fatalf("duplicate node at page boundary: %+v", item)
		}
	}
	personPath := "entities/" + person.ID + "/related"
	owner.call("GET", personPath+"?entity_kind=project", nil, 200, &nearby)
	if nearby.Kind != "person" || len(nearby.Related) != 1 || nearby.Related[0].ID != project ||
		nearby.Related[0].Source != person.Source {
		t.Fatalf("person navigation lost the project or shared evidence: %+v", nearby)
	}
	owner.call("GET", "projects/"+person.ID, nil, 404, nil)
	other.call("GET", personPath, nil, 404, nil)
	if _, err := a.db.Exec(t.Context(), `UPDATE sources SET suppressed=true WHERE owner=$1 AND id=$2`, owner.owner, person.Source); err != nil {
		t.Fatal(err)
	}
	owner.call("GET", personPath, nil, 200, &nearby)
	if nearby.HasMore || len(nearby.Related) != 0 {
		t.Fatalf("suppressed evidence continued to expose relationships: %+v", nearby)
	}
}
