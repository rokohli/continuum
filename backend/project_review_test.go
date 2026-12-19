//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectReviewReplacesOnlyManagedSection(t *testing.T) {
	doc := &reviewDocument{
		Body:    "# My checklist\n\n" + reviewStart + "\nold review\n" + reviewEnd + "\n\nKeep my note.\n",
		Entries: []reviewEntry{{ID: "E1", Title: "Confirm the target board", Kind: "Tracked task", State: "open"}},
	}
	body, err := renderProjectReview(doc, []string{"E1"})
	if err != nil || !strings.HasPrefix(body, "# My checklist\n\n"+reviewStart) || !strings.HasSuffix(body, reviewEnd+"\n\nKeep my note.\n") ||
		strings.Contains(body, "old review") || strings.Count(body, reviewStart) != 1 {
		t.Fatalf("managed section replacement changed unrelated text: %q (%v)", body, err)
	}
}

func TestProjectReviewEvidenceForNamedExperiment(t *testing.T) {
	goal := "Review unfinished work on Atlas’s current price-collar feasibility experiment."
	tasks := []reviewTask{{Title: "Verify price collar timing"}, {Title: "Implement the v0 prototype"}}
	sources := []reviewRecord{
		{reviewSource: reviewSource{Title: "Current results"}, Kind: "local_file", Body: "See experiments/price_collar/RESULTS.md."},
		{reviewSource: reviewSource{Title: "Earlier v0 prototype"}, Body: "The old architecture used four routing stages."},
		{reviewSource: reviewSource{Title: "Previous proposal"}, Kind: "pull", State: "closed", Body: "Proposed the price-collar feasibility experiment."},
	}
	tasks, sources = focusReviewEvidence(goal, tasks, sources)
	if len(tasks) != 1 || tasks[0].Title != "Verify price collar timing" || len(sources) != 1 || sources[0].Title != "Current results" {
		t.Fatalf("wrong experiment evidence: %+v %+v", tasks, sources)
	}
}

func TestProjectReviewPlansAndVerifiesChecklistAndCalendar(t *testing.T) {
	f := newPersonalFixture(t)
	ctx := t.Context()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	const file = "work/checklist.md"
	const original = "# Atlas\n- [x] Token migration\n"
	f.check(os.WriteFile(filepath.Join(f.root, file), []byte(original), 0600))
	var sourceID string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'atlas-checklist','local_file',$3,$4,'',now(),jsonb_build_object('FilePath',$3::text),'fixture-file') RETURNING id`,
		f.user.owner, f.files, file, original).Scan(&sourceID))
	tx, err := f.a.db.Begin(ctx)
	f.check(err)
	f.check(linkImportProject(ctx, tx, f.user.owner, sourceID, "Atlas", "confirmed"))
	for _, item := range []struct{ kind, title, body string }{
		{"ai_conversation", "Atlas discussion", "We decided to use MySQL for the database.\nPagination remains a concern."},
		{"local_file", "Atlas implementation notes", "The parser is ready for regression coverage.\n\nWe decided to use PostgreSQL for the database.\n\n## Limitations\n\nThe target speed grade is unverified."},
	} {
		var id string
		f.check(tx.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,$4,$3,$5,'',now(),'{}','fixture-evidence') RETURNING id`, f.user.owner, f.files, item.title, item.kind, item.body).Scan(&id))
		f.check(linkImportProject(ctx, tx, f.user.owner, id, "Atlas", "confirmed"))
	}
	_, err = tx.Exec(ctx, `WITH notes AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES ($1,$2,'old-checklist','local_file','Revoked checklist','Unlinked checklist contents','',now(),'{"FilePath":"old/checklist.md"}','revoked-checklist'),
 ($1,$2,'old-notes','local_file','Revoked notes','Unlinked notes contents','',now(),'{}','revoked-notes') RETURNING owner,id
 ) INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT n.owner,n.id,e.id,r.relationship FROM notes n JOIN entities e ON e.owner=n.owner AND e.identifier='atlas'
 CROSS JOIN (VALUES ('import'),('excluded')) r(relationship)`, f.user.owner, f.files)
	f.check(err)
	_, err = tx.Exec(ctx, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at)
 SELECT s.owner,s.id,'semantic',v.statement,'observed_statement',.75,'fixture',v.statement,'decision','database','atlas','approved',v.fact_at::date
 FROM sources s JOIN (VALUES ('Atlas discussion','We decided to use MySQL for the database.','2026-10-01'),
 ('Atlas implementation notes','We decided to use PostgreSQL for the database.','2026-10-02')) v(title,statement,fact_at) ON s.title=v.title
 WHERE s.owner=$1`, f.user.owner)
	f.check(err)
	f.check(tx.Commit(ctx))
	_, err = f.a.db.Exec(ctx, `INSERT INTO tasks(owner,title,project,status) VALUES
 ($1,'Test the quartz importer','Atlas','open'),($1,'Token migration','Atlas','completed'),($1,'Unrelated private task','Other','open')`, f.user.owner)
	f.check(err)
	settingsInput := map[string]any{"inference": "ollama", "model": "fixture", "timezone": "America/Chicago"}
	settingsInput["weekdayHours"] = weekdayHours{Start: "16:45", End: "13:15"}
	f.user.call("PATCH", "settings", settingsInput, 400, nil)
	hours := weekdayHours{Start: "13:15", End: "16:45"}
	settingsInput["weekdayHours"] = hours
	f.user.call("PATCH", "settings", settingsInput, 200, nil)
	delete(settingsInput, "weekdayHours")
	var saved settings
	f.user.call("PATCH", "settings", settingsInput, 200, &saved)
	if saved.WeekdayHours == nil || *saved.WeekdayHours != hours {
		t.Fatalf("updating other settings cleared weekday hours: %+v", saved)
	}
	settingsInput["resetWeekdayHours"] = true
	settingsInput["weekdayHours"] = hours
	f.user.call("PATCH", "settings", settingsInput, 400, nil)
	delete(settingsInput, "weekdayHours")
	f.user.call("PATCH", "settings", settingsInput, 200, nil)
	saved = settings{}
	f.user.call("GET", "settings", nil, 200, &saved)
	defaultStart, defaultEnd, ok := saved.WeekdayHours.clocks()
	if saved.WeekdayHours != nil || saved.Timezone != "America/Chicago" || saved.Model != "fixture" || !ok ||
		defaultStart.Format("15:04") != "09:00" || defaultEnd.Format("15:04") != "17:00" {
		t.Fatalf("reset must remove the custom window and preserve workspace settings: %+v", saved)
	}
	delete(settingsInput, "resetWeekdayHours")
	settingsInput["weekdayHours"] = hours
	f.user.call("PATCH", "settings", settingsInput, 200, nil)
	f.deferProviderSync()
	f.user.call("POST", "workflows", workflowInput{Goal: "Review the wrong project", ProjectReview: true, Project: "Other"}, 422, nil)
	f.user.call("POST", "workflows", workflowInput{Goal: "Review the wrong project", ProjectReview: true, Project: "Other", Steps: []workflowStepInput{eventStep()}}, 400, nil)
	const originalNote = "The Atlas deployment freeze starts December 20."
	const correctedNote = "The Atlas deployment freeze starts January 5."
	var note struct{ ID string }
	f.user.call("POST", "memory", map[string]string{
		"kind": "note", "project": "Atlas", "statement": originalNote,
	}, 200, &note)
	correctNote := func(statement string) {
		f.user.call("PATCH", "memory/"+note.ID, map[string]string{"statement": statement}, 200, &note)
	}
	correctNote(correctedNote)
	badSelection, superseded := true, false
	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "localhost:11434" {
			return f.provider(req)
		}
		if req.URL.Path == "/api/show" {
			return respond(200, `{}`), nil
		}
		raw, err := io.ReadAll(req.Body)
		f.check(err)
		for _, text := range []string{"Test the quartz importer", "Token migration", "Pagination remains a concern", "The parser is ready for regression coverage"} {
			if !strings.Contains(string(raw), text) {
				t.Fatalf("project context did not contain %q", text)
			}
		}
		if !strings.Contains(string(raw), correctedNote) || strings.Contains(string(raw), originalNote) {
			t.Fatal("planner did not receive the current saved note")
		}
		if strings.Contains(string(raw), "Unrelated private task") || strings.Contains(string(raw), "Unlinked notes contents") {
			t.Fatal("unrelated or revoked project evidence reached the planner")
		}
		if strings.Contains(string(raw), "We decided to use MySQL for the database.") == superseded {
			t.Fatal("decision resolution was not reflected in the planner evidence")
		}
		var request struct{ Messages []struct{ Content string } }
		f.check(json.Unmarshal(raw, &request))
		var data struct{ ProjectEvidence []reviewEntry }
		f.check(json.Unmarshal([]byte(request.Messages[1].Content), &data))
		var ids []string
		for _, entry := range data.ProjectEvidence {
			if entry.State == "open" || strings.Contains(entry.Passage, "Pagination remains a concern.") || entry.Passage == "The parser is ready for regression coverage." || entry.Passage == correctedNote {
				ids = append(ids, entry.ID)
			}
		}
		if badSelection {
			ids = append(ids, "The target speed grade is confirmed")
		}
		content, _ := json.Marshal(map[string]any{"evidence": ids, "calendar": map[string]string{
			"title": "Review Atlas", "calendar": "wrong calendar", "start": "2099-10-07T10:00:00Z", "end": "2099-10-07T10:30:00Z", "timezone": "UTC",
		}})
		reply, _ := json.Marshal(map[string]any{"message": map[string]string{"content": string(content)}, "prompt_eval_count": 250, "eval_count": 80})
		return respond(200, string(reply)), nil
	})
	input := workflowInput{Goal: "Review unfinished work on my project and update the checklist. Reserve a 60-minute session at the next available business-hour time on the default selected calendar.", ProjectReview: true}
	staleChoice := input
	staleChoice.Checklist = "checklist.md"
	f.user.call("POST", "workflows", staleChoice, 422, nil)
	f.user.call("POST", "workflows", input, 409, nil)
	badSelection = false
	unresolved := f.request(input)
	correctNote("The Atlas deployment freeze starts January 6.")
	f.decide(unresolved, "approve", 409)
	correctNote(correctedNote)
	_, err = f.a.db.Exec(ctx, `UPDATE memories SET decision_state='replacement' WHERE owner=$1 AND statement='We decided to use PostgreSQL for the database.'`, f.user.owner)
	f.check(err)
	superseded = true
	f.decide(unresolved, "approve", 409)
	explicit := input
	explicit.Goal = "Review unfinished work on my project and update the checklist. Schedule a session for October 7, 2099 at 10:00 UTC on the default calendar, not at the next available time."
	exact := f.load(f.request(explicit), "awaiting_approval", "approval", "approval").Steps[1].Payload
	if exact.Calendar != "primary" || exact.Start != "2099-10-07T10:00:00Z" || exact.End != "2099-10-07T10:30:00Z" {
		t.Fatalf("expected the explicit time when the next available time was declined: %+v", exact)
	}
	explicit.Goal = "Review Atlas, update the checklist, and schedule a session on the default calendar. Start 2099-10-08T14:00:00-05:00. End 2099-10-08T14:15:00-05:00. Time zone America/Chicago."
	exact = f.load(f.request(explicit), "awaiting_approval", "approval", "approval").Steps[1].Payload
	if exact.Calendar != "primary" || exact.Start != "2099-10-08T14:00:00-05:00" || exact.End != "2099-10-08T14:15:00-05:00" || exact.Timezone != "America/Chicago" {
		t.Fatalf("expected the supplied timestamps and zone over the model values: %+v", exact)
	}
	explicit.Goal = strings.Replace(explicit.Goal, "America/Chicago", "UTC", 1)
	var timingProblem struct{ Code string }
	f.user.call("POST", "workflows", explicit, 422, &timingProblem)
	if timingProblem.Code != "project_calendar_time" {
		t.Fatalf("expected a timing clarification, got %+v", timingProblem)
	}
	explicit.CalendarTiming = "Start 2099-10-09T15:00:00-05:00. End 2099-10-09T15:30:00-05:00. Time zone America/Chicago."
	exact = f.load(f.request(explicit), "awaiting_approval", "approval", "approval").Steps[1].Payload
	if exact.Start != "2099-10-09T15:00:00-05:00" || exact.End != "2099-10-09T15:30:00-05:00" || exact.Timezone != "America/Chicago" || exact.Calendar != "primary" || f.writes != 0 {
		t.Fatalf("expected the follow-up to replace only the invalid approved time proposal: %+v", exact)
	}
	plan := f.request(input)
	recap := func(question string) assistantReply {
		t.Helper()
		var reply assistantReply
		f.user.call("POST", "memory/search", map[string]any{"question": question, "assistant": true}, 200, &reply)
		return reply
	}
	if reply := recap("What did you do for Atlas?"); reply.Workflow != "" || len(reply.Items) != 0 || !strings.Contains(reply.Answer, "didn’t find a verified workflow") {
		t.Fatalf("an approval proposal is not a verified result: %+v", reply)
	}
	view := f.load(plan, "awaiting_approval", "approval", "approval")
	sources, _ := view.Evidence["projectSources"].([]any)
	if view.Evidence["project"] != "Atlas" || view.Evidence["sourceID"] != sourceID || len(sources) != 3 ||
		view.Calls != 1 || view.Tokens == nil || *view.Tokens != 330 || f.writes != 0 {
		t.Fatalf("unexpected proposal: %+v", view)
	}
	p := view.Steps[1].Payload
	start, err := time.Parse(time.RFC3339, p.Start)
	f.check(err)
	end, err := time.Parse(time.RFC3339, p.End)
	f.check(err)
	if p.Calendar != "primary" || p.Timezone != "America/Chicago" || end.Sub(start) != time.Hour ||
		start.Format("15:04") < hours.Start || end.Format("15:04") > hours.End ||
		!strings.Contains(fmt.Sprint(view.Evidence["reason"]), "13:15–16:45 in America/Chicago") {
		t.Fatalf("expected a one-hour slot in the saved hours with an explanation: %+v, %v", p, view.Evidence)
	}
	revised := view.Steps[0].Payload.Body
	if !strings.HasPrefix(revised, original) || !strings.Contains(revised, "- [ ] Test the quartz importer (Tracked task · open)") ||
		!strings.Contains(revised, "Atlas discussion") || !strings.Contains(revised, "Pagination remains a concern.") ||
		!strings.Contains(revised, correctedNote) || strings.Contains(revised, originalNote) ||
		!strings.Contains(revised, "The target speed grade is unverified.") || strings.Contains(revised, "speed grade is confirmed") || strings.Contains(revised, "MySQL") {
		t.Fatalf("wrong evidence-bound checklist: %s", revised)
	}
	before, err := os.ReadFile(filepath.Join(f.root, file))
	f.check(err)
	if string(before) != original {
		t.Fatal("checklist changed before approval")
	}
	f.user.call("POST", "workflows/"+plan.ID+"/approve", map[string]any{"hash": "stale", "version": plan.Version}, 409, nil)
	_, err = f.a.db.Exec(ctx, `UPDATE tasks SET status='completed' WHERE owner=$1 AND title='Test the quartz importer'`, f.user.owner)
	f.check(err)
	f.decide(plan, "approve", 409)
	_, err = f.a.db.Exec(ctx, `UPDATE tasks SET status='open' WHERE owner=$1 AND title='Test the quartz importer'`, f.user.owner)
	f.check(err)
	_, err = f.a.db.Exec(ctx, `UPDATE sources SET content_hash='changed-support' WHERE owner=$1 AND title='Atlas discussion'`, f.user.owner)
	f.check(err)
	f.decide(plan, "approve", 409)
	f.load(plan, "awaiting_approval", "approval", "approval")
	plan = f.request(input)
	_, err = f.a.db.Exec(ctx, `UPDATE tasks SET updated_at=now() WHERE owner=$1 AND title='Token migration'`, f.user.owner)
	f.check(err)
	f.decide(plan, "approve", 200)
	f.work()
	f.load(plan, "running", "verified", "queued")
	if reply := recap("What did you do for Atlas?"); reply.Workflow != plan.ID || len(reply.Items) != 1 || !strings.Contains(reply.Answer, "unverified steps") {
		t.Fatalf("expected only the verified file step while Calendar is queued: %+v", reply)
	}
	_, err = f.a.db.Exec(ctx, `UPDATE sources SET content_hash='updated-by-indexer' WHERE id=$1`, sourceID)
	f.check(err)
	f.work()
	view = f.load(plan, "completed", "verified", "verified")
	after, err := os.ReadFile(filepath.Join(f.root, file))
	f.check(err)
	if string(after) != revised || f.writes != 1 || f.reads != 1 || len(view.Steps[1].Payload.Attendees) != 0 {
		t.Fatalf("unexpected verification outcomes, writes=%d reads=%d", f.writes, f.reads)
	}
	var taskStatus string
	f.check(f.a.db.QueryRow(ctx, `SELECT status FROM tasks WHERE owner=$1 AND title='Test the quartz importer'`, f.user.owner).Scan(&taskStatus))
	if taskStatus != "open" {
		t.Fatalf("reviewing and scheduling an unfinished task must leave it open, got %q", taskStatus)
	}
	_, err = f.a.db.Exec(ctx, `WITH other AS (
 INSERT INTO workflows(owner,goal,evidence,step_count,approved_at) VALUES($1,'Unrelated goal','{"project":"Other"}',1,now()+interval '1 second') RETURNING owner,id
 ) INSERT INTO runs(owner,tool,payload,payload_hash,state,workflow,workflow_step)
 SELECT owner,'calendar.create','{"title":"Unrelated event"}','','verified',id,1 FROM other`, f.user.owner)
	f.check(err)
	reply := recap("What did you do for Atlas?")
	if reply.Workflow != plan.ID || len(reply.Items) != 2 || !strings.Contains(reply.Items[0].Title, "checklist.md") || reply.Items[1].Title != "Review Atlas" ||
		!strings.Contains(reply.Items[1].Detail, " – ") || strings.Contains(reply.Answer, "unverified steps") {
		t.Fatalf("expected project-only, verified outcomes with the event time: %+v", reply)
	}
	f.check(os.WriteFile(filepath.Join(f.root, file), []byte(original), 0600))
	next := f.request(input)
	f.decide(next, "approve", 200)
	f.work()
	f.load(next, "running", "verified", "queued")
	_, err = f.a.db.Exec(ctx, `UPDATE tasks SET project='Other' WHERE owner=$1 AND title='Test the quartz importer'`, f.user.owner)
	f.check(err)
	f.work()
	f.load(next, "partially_completed", "verified", "failed")
	if f.writes != 1 || f.reads != 1 {
		t.Fatalf("changed project membership must prevent the queued Calendar write: writes=%d reads=%d", f.writes, f.reads)
	}
	t.Logf("planning_ms=%d model_calls=%d fixture_model_tokens=%d verified_file_edits=2 calendar_writes=%d calendar_readbacks=%d", view.Planning, view.Calls, *view.Tokens, f.writes, f.reads)
}

func TestProjectReviewSlotSkipsWeekendAndBusyTime(t *testing.T) {
	f := newPersonalFixture(t)
	ctx := t.Context()
	c, err := f.a.workflowConnection(ctx, f.user.owner, "calendar")
	f.check(err)
	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/freeBusy") {
			return f.provider(req)
		}
		return respond(200, `{"calendars":{"owner@example.test":{"busy":[
 {"start":"2030-04-01T10:00:00Z","end":"2030-04-01T11:00:00Z"},
 {"start":"2030-04-01T08:00:00Z","end":"2030-04-01T09:30:00Z"}
]}}}`), nil
	})
	saturday := time.Date(2030, time.March, 30, 10, 0, 0, 0, time.UTC)
	p, err := f.a.nextProjectReviewSlot(ctx, c, action{Calendar: "primary", Timezone: "UTC"}, saturday, time.Hour, nil)
	f.check(err)
	if p.Start != "2030-04-01T11:00:00Z" || p.End != "2030-04-01T12:00:00Z" {
		t.Fatalf("wrong next available slot: %+v", p)
	}
}
