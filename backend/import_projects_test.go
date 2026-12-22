package main

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestProjectSourcesGroupLocalFileSectionsBeforePagination(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	var project, exactSection string
	err := a.db.QueryRow(t.Context(), `WITH p AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), connections_added AS (
 INSERT INTO connections(owner,provider) VALUES($1,'files'),($1,'github') RETURNING id,provider
 ), documents AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash,suppressed)
 SELECT $1,c.id,n::text,'local_file',file_path,repeat('File text. ',30)||
 CASE WHEN n=71 THEN 'Peculiar release requirement' ELSE 'Other material' END,
 '',now(),jsonb_build_object('FilePath',file_path,'FileSection',section),n::text,n=75
 FROM connections_added c CROSS JOIN generate_series(1,76) n
 CROSS JOIN LATERAL (SELECT CASE WHEN n=74 THEN 'other/Backlog.md' ELSE 'project/Backlog.md' END file_path,
 CASE WHEN n=74 THEN 1 ELSE n END section) files
 WHERE c.provider='files'
 UNION ALL SELECT $1,c.id,'pull','pull','Open pull request','','',now(),'{}','pull',false
 FROM connections_added c WHERE c.provider='github'
 RETURNING id,remote_id
 ), links AS (
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,s.id,p.id,'confirmed' FROM documents s CROSS JOIN p WHERE s.remote_id<>'76'
 )
 SELECT p.id,s.id FROM p CROSS JOIN documents s WHERE s.remote_id='71'`, owner.owner).Scan(&project, &exactSection)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Events []struct {
			Title, Source string
			Sections      []struct {
				Source, Excerpt string
				Section         int
			}
		}
	}
	path := "projects/" + project
	for _, view := range []string{"sources", "files"} {
		owner.call("GET", path+"?view="+view, nil, 200, &result)
		if len(result.Events) != 3 {
			t.Fatalf("expected two separate files and one pull request in %s, got %d entries", view, len(result.Events))
		}
		for _, item := range result.Events {
			switch item.Title {
			case "project/Backlog.md":
				if len(item.Sections) != 73 || item.Sections[70].Section != 71 || item.Sections[70].Source != exactSection {
					t.Fatalf("group did not retain the expected sections and evidence IDs")
				}
			case "other/Backlog.md":
				if len(item.Sections) != 1 {
					t.Fatal("grouping merged two files with the same basename")
				}
			case "Open pull request":
				if len(item.Sections) != 0 {
					t.Fatal("provider item became a file")
				}
			default:
				t.Fatalf("unexpected source: %s", item.Title)
			}
		}
	}
	owner.call("GET", path+"?view=sources&entry_query=peculiar", nil, 200, &result)
	if len(result.Events) != 1 || len(result.Events[0].Sections) != 1 {
		t.Fatal("a section match should return its file with only the matching section")
	}
	match := result.Events[0].Sections[0]
	if match.Source != exactSection || !strings.Contains(match.Excerpt, "Peculiar release requirement") {
		t.Fatalf("filtered section lost its evidence or matching excerpt: %+v", match)
	}
}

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
		OpenTaskCount        int `json:"open_task_count"`
		Tasks                []struct{ Title, Status string }
		NextTasks            []struct{ Title string }         `json:"next_tasks"`
		BlockedTasks         []struct{ Title string }         `json:"blocked_tasks"`
		OpenPulls            []struct{ Title, Source string } `json:"open_pulls"`
		ReportedFollowUps    []struct {
			Source     string
			FollowUp   string `json:"follow_up"`
			AgentState string `json:"agent_state"`
		} `json:"reported_follow_ups"`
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
	if _, err := a.db.Exec(t.Context(), `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_type,fact_key,decision_state,fact_at)
 SELECT $1,s.id,'semantic','Proposal '||n,'user',1,'manual','decision','proposal-'||n,'proposal',now()+n*interval '1 day'
 FROM sources s CROSS JOIN generate_series(1,52) AS n WHERE (s.owner,s.id)=($1,$2)`, owner.owner, source); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `WITH waiting AS (
 INSERT INTO tasks(owner,project,title,status,priority) VALUES($1,'atlas','Wait for the approval','open',1) RETURNING id
 )
 INSERT INTO task_dependencies(owner,task,dependency)
 SELECT $1,waiting.id,t.id FROM waiting CROSS JOIN tasks t WHERE t.owner=$1 AND t.title='Old blocked commitment'`, owner.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO tasks(owner,project,title,status,priority)
 SELECT $1,'atlas','New commitment '||n,'open',3 FROM generate_series(1,26) AS n`, owner.owner); err != nil {
		t.Fatal(err)
	}
	owner.call("GET", path+"?view=decisions", nil, 200, &timeline)
	if len(timeline.Events) != 50 || timeline.Events[0].Statement != "Proposal 52" {
		t.Fatalf("expected a full page of newer proposals: %+v", timeline.Events)
	}
	owner.call("GET", path+"?view=current-decisions", nil, 200, &timeline)
	if len(timeline.Events) != 1 || timeline.Events[0].Source != source || timeline.Events[0].Statement != "Adopt the revised plan" {
		t.Fatalf("current decision was crowded out by proposals: %+v", timeline.Events)
	}
	if len(timeline.NextTasks) != 4 || timeline.NextTasks[0].Title != "Old open commitment" ||
		len(timeline.BlockedTasks) != 2 || timeline.BlockedTasks[0].Title != "Wait for the approval" {
		t.Fatalf("next tasks and blockers were not separated: next=%+v blocked=%+v", timeline.NextTasks, timeline.BlockedTasks)
	}
	owner.call("GET", path+"?view=blockers", nil, 200, &timeline)
	if len(timeline.Events) != 1 || timeline.Events[0].Source != source || timeline.Events[0].Statement != "Blocker: approval outstanding" {
		t.Fatalf("recorded blocker lost its original evidence: %+v", timeline.Events)
	}
	owner.call("GET", path+"?view=decisions&entry_query=REVISED", nil, 200, &timeline)
	if len(timeline.Events) != 1 || timeline.Events[0].Source != source || timeline.Events[0].Statement != "Adopt the revised plan" {
		t.Fatalf("timeline search did not find the older decision on page one: %+v", timeline.Events)
	}
	owner.call("GET", path+"?view=current-decisions&entry_query=Proposal", nil, 200, &timeline)
	if len(timeline.Events) != 0 {
		t.Fatalf("filter resurfaced proposals in current decisions: %+v", timeline.Events)
	}
	owner.call("GET", path+"?view=agents&task_query=OLD+OPEN", nil, 200, &timeline)
	if timeline.OpenTaskCount != 1 || len(timeline.Tasks) != 1 || timeline.Tasks[0].Title != "Old open commitment" {
		t.Fatalf("commitment search did not find the older task on page one: count=%d tasks=%+v", timeline.OpenTaskCount, timeline.Tasks)
	}
	owner.call("GET", path+"?view=agents&task_offset=25", nil, 200, &timeline)
	if timeline.OpenTaskCount != 29 || timeline.Tasks[3].Title != "Old open commitment" {
		t.Fatalf("older open commitment was not reachable: count=%d tasks=%+v", timeline.OpenTaskCount, timeline.Tasks)
	}
	if _, err := a.db.Exec(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider) VALUES($1,'codex') RETURNING id
 ), reports AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,state,'agent_handoff',state,'','',now()-interval '1 day',
 jsonb_build_object('State',state,'Handoff',jsonb_build_object('next_action',CASE WHEN state='agent_reported' THEN 'Review rollout evidence' END,
 'remaining','Check the migration notes')),state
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
	if _, err := a.db.Exec(t.Context(), `WITH pulls AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash,suppressed)
 SELECT $1,s.connection,state,'pull','Pull '||state,'','',now(),jsonb_build_object('State',CASE WHEN state='closed' THEN 'closed' ELSE 'open' END),
 state,state='suppressed'
 FROM sources s CROSS JOIN (VALUES ('open'),('closed'),('suppressed')) r(state) WHERE (s.owner,s.id)=($1,$3)
 RETURNING id
 )
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT $1,id,$2,'confirmed' FROM pulls`, owner.owner, project, source); err != nil {
		t.Fatal(err)
	}
	owner.call("GET", path+"?view=current-decisions", nil, 200, &timeline)
	if len(timeline.OpenPulls) != 1 || timeline.OpenPulls[0].Title != "Pull open" || timeline.OpenPulls[0].Source == "" {
		t.Fatalf("open pull requests lost provenance or included closed/suppressed sources: %+v", timeline.OpenPulls)
	}
	followUps := make(map[string]string)
	for _, item := range timeline.ReportedFollowUps {
		if item.Source == "" {
			t.Fatalf("agent follow-up missing source: %+v", item)
		}
		followUps[item.AgentState] = item.FollowUp
	}
	if len(followUps) != 2 || followUps["agent_reported"] != "Review rollout evidence" || followUps["verified"] != "Check the migration notes" {
		t.Fatalf("agent follow-ups lost their report state or indexed text: %+v", timeline.ReportedFollowUps)
	}
	for _, view := range []string{"decisions", "current-decisions", "blockers", "files", "agents", "agent-review"} {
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

func TestProjectObjectivesAndRecordedStatusCoverage(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	folder := "/Users/test/Atlas"
	roadmapBody := "---\nproject: Atlas\nobjective: Ship verified artifact handoffs\nobjectives:\n  - Keep retrieval evaluation reproducible\nstatus: Initial baseline ready\n---\n# Atlas Notes\nGoal: Unify project status provenance\n"
	olderStatusBody := "Project: Atlas\nStatus: Older local file status\nObjective: Ship verified artifact handoffs\n"
	newerStatusBody := "Project: Atlas\nStatus: Canary rollout approved\n"
	owner.call("POST", "connections/files/host-sync", map[string]any{
		"folders": []string{folder},
		"files": []map[string]any{
			{"path": folder + "/roadmap.md", "modifiedNanos": time.Now().Add(-4 * time.Hour).UnixNano(),
				"contentBase64": base64.StdEncoding.EncodeToString([]byte(roadmapBody))},
			{"path": folder + "/status-old.md", "modifiedNanos": time.Now().Add(-3 * time.Hour).UnixNano(),
				"contentBase64": base64.StdEncoding.EncodeToString([]byte(olderStatusBody))},
			{"path": folder + "/status-new.md", "modifiedNanos": time.Now().Add(-1 * time.Hour).UnixNano(),
				"contentBase64": base64.StdEncoding.EncodeToString([]byte(newerStatusBody))},
		},
	}, 200, nil)

	var project, roadmapSource, statusNewSource string
	if err := a.db.QueryRow(t.Context(), `SELECT id FROM entities WHERE owner=$1 AND kind='project' AND identifier='atlas'`, owner.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT id FROM sources WHERE owner=$1 AND title=$2`, owner.owner, folder+"/roadmap.md").Scan(&roadmapSource); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT id FROM sources WHERE owner=$1 AND title=$2`, owner.owner, folder+"/status-new.md").Scan(&statusNewSource); err != nil {
		t.Fatal(err)
	}
	// Unverified agent-reported claims and assistant proposals must not become verified project status or goals.
	if _, err := a.db.Exec(t.Context(), `WITH c AS (
 INSERT INTO connections(owner,provider) VALUES($1,'codex') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT $1,c.id,'agent-claim','agent_handoff','Agent claim','','',now()+interval '1 hour',
 '{"State":"agent_reported"}'::jsonb,'agent-claim' FROM c RETURNING id
 ), link AS (
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,$2,'agent_reported' FROM s
 )
 INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_type,fact_key,fact_at)
 SELECT $1,s.id,'semantic',v.statement,'assistant_claim',0.5,'manual','project',v.statement,now()+interval '1 hour'
 FROM s CROSS JOIN (VALUES ('Status: Unverified agent claim'),('Objective: Unverified agent objective')) AS v(statement)`, owner.owner, project); err != nil {
		t.Fatal(err)
	}

	type overview struct {
		KnownStatus  string `json:"known_status"`
		StatusSource string `json:"status_source"`
		Objectives   []struct {
			Source    string `json:"source"`
			Statement string `json:"statement"`
		} `json:"objectives"`
	}
	var out overview
	owner.call("GET", "projects/"+project, nil, 200, &out)
	if out.KnownStatus != "Status: Canary rollout approved" || out.StatusSource != statusNewSource {
		t.Fatalf("expected newest local_file status and source, got %+v (want source %s)", out, statusNewSource)
	}
	wantObjectives := map[string]string{
		"Ship verified artifact handoffs":       roadmapSource,
		"Keep retrieval evaluation reproducible": roadmapSource,
		"Unify project status provenance":        roadmapSource,
	}
	if len(out.Objectives) != len(wantObjectives) {
		t.Fatalf("expected %d deduplicated objectives, got %+v", len(wantObjectives), out.Objectives)
	}
	for _, obj := range out.Objectives {
		if wantObjectives[obj.Statement] != obj.Source {
			t.Fatalf("unexpected objective provenance: %+v", obj)
		}
	}

	// Recording a newer user note updates status, and forgetting it falls back to the previous valid status.
	var note struct {
		ID     string `json:"id"`
		Source string `json:"source"`
	}
	owner.call("POST", "memory", map[string]any{
		"statement": "Status: Owner verified release readiness",
		"kind":      "note",
		"category":  "semantic",
		"project":   project,
	}, 200, &note)
	owner.call("GET", "projects/"+project, nil, 200, &out)
	if out.KnownStatus != "Status: Owner verified release readiness" || out.StatusSource != note.Source {
		t.Fatalf("expected user_note status to take precedence, got %+v", out)
	}
	owner.call("DELETE", "memory/"+note.ID, nil, 200, nil)
	owner.call("GET", "projects/"+project, nil, 200, &out)
	if out.KnownStatus != "Status: Canary rollout approved" || out.StatusSource != statusNewSource {
		t.Fatalf("expected fallback to local_file status after forget, got %+v", out)
	}

	// Correcting and forgetting a Markdown frontmatter status memory must override the FileNote fallback.
	frontmatterOnlyFolder := "/Users/test/Beacon"
	frontmatterBody := "---\nproject: Beacon\nstatus: Initial baseline ready\n---\n# Beacon\nInitial rollout notes.\n"
	owner.call("POST", "connections/files/host-sync", map[string]any{
		"folders": []string{frontmatterOnlyFolder},
		"files": []map[string]any{
			{"path": frontmatterOnlyFolder + "/roadmap.md", "modifiedNanos": time.Now().Add(-2 * time.Hour).UnixNano(),
				"contentBase64": base64.StdEncoding.EncodeToString([]byte(frontmatterBody))},
		},
	}, 200, nil)
	var beaconProject, beaconSource, fmStatusMemID string
	if err := a.db.QueryRow(t.Context(), `SELECT id FROM entities WHERE owner=$1 AND kind='project' AND identifier='beacon'`, owner.owner).Scan(&beaconProject); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(t.Context(), `SELECT s.id,m.id FROM sources s JOIN memories m ON (m.owner,m.source)=(s.owner,s.id)
 WHERE s.owner=$1 AND s.title=$2 AND m.invalidated_at IS NULL AND m.statement ~* '^status:'`, owner.owner, frontmatterOnlyFolder+"/roadmap.md").Scan(&beaconSource, &fmStatusMemID); err != nil {
		t.Fatal(err)
	}
	var corrected struct {
		ID string `json:"id"`
	}
	owner.call("PATCH", "memory/"+fmStatusMemID, map[string]string{"statement": "Status: Canary rollout paused"}, 200, &corrected)
	var afterCorrect overview
	owner.call("GET", "projects/"+beaconProject, nil, 200, &afterCorrect)
	if afterCorrect.KnownStatus != "Status: Canary rollout paused" || afterCorrect.StatusSource != beaconSource {
		t.Fatalf("expected corrected status to override frontmatter metadata at the same timestamp, got %+v", afterCorrect)
	}
	owner.call("DELETE", "memory/"+corrected.ID, nil, 200, nil)
	var afterForget overview
	owner.call("GET", "projects/"+beaconProject, nil, 200, &afterForget)
	if afterForget.KnownStatus != "" || afterForget.StatusSource != "" {
		t.Fatalf("expected forgotten frontmatter status to stay excluded from known_status, got %+v", afterForget)
	}
	other.call("GET", "projects/"+project, nil, 404, nil)
}
