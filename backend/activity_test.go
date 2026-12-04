package main

import (
	"strings"
	"testing"
)

func TestActivityClassificationRetainsHistory(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	ctx := t.Context()
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := a.db.Exec(ctx, `WITH items(label,life,state) AS (VALUES
 ('Current approval',interval '1 hour','approval'),('Expired approval',interval '-1 hour','approval'),
 ('Running work',interval '1 hour','executing'),('Unknown outcome',interval '-1 hour','uncertain'),
 ('Verified work',interval '-1 hour','verified'))
 INSERT INTO runs(owner,tool,payload,payload_hash,state,execute_until)
 SELECT $1,'email.draft',jsonb_build_object('subject',label),label,state,now()+life FROM items`, c.owner)
	check(err)
	var runs []struct {
		Title, ID string
		Group     string `json:"activity_group"`
	}
	c.call("GET", "runs", nil, 200, &runs)
	want := map[string]string{
		"Current approval": "approval", "Expired approval": "history", "Running work": "running",
		"Unknown outcome": "attention", "Verified work": "history",
	}
	if len(runs) != len(want) {
		t.Fatalf("expected %d runs, got %+v", len(want), runs)
	}
	for _, run := range runs {
		if run.Group != want[run.Title] {
			t.Fatalf("run %+v was grouped incorrectly", run)
		}
	}

	instructions := "Review the project and " + strings.Repeat("use all the original instructions, ", 7)
	var workflowID string
	check(a.db.QueryRow(ctx, `WITH planned AS (
 INSERT INTO workflows(owner,goal,step_count,expires_at) VALUES($1,$2,1,now()-interval '1 hour') RETURNING owner,id
 ), step AS (
 INSERT INTO runs(owner,workflow,workflow_step,tool,payload,payload_hash,state)
 SELECT owner,id,1,'calendar.create','{"title":"Project review"}','calendar-plan','approval' FROM planned
 ) SELECT id FROM planned`, c.owner, instructions).Scan(&workflowID))
	var workflows []struct {
		Title, Goal, State string
		Group              string `json:"activity_group"`
	}
	c.call("GET", "workflows", nil, 200, &workflows)
	if len(workflows) != 1 || workflows[0].Title != "Project review" || workflows[0].Goal != instructions || workflows[0].State != "expired" || workflows[0].Group != "history" {
		t.Fatalf("expired workflow lost its history, title or original instructions: %+v", workflows)
	}
	check(a.schedule(ctx))
	var expiryNotes int
	check(a.db.QueryRow(ctx, `SELECT count(*) FROM run_events e JOIN runs r ON (r.owner,r.id)=(e.owner,e.run)
 WHERE e.owner=$1 AND r.workflow=$2 AND r.state='expired' AND e.stage='expired'`, c.owner, workflowID).Scan(&expiryNotes))
	if expiryNotes != 1 {
		t.Fatalf("expected one workflow step expiration receipt, got %d", expiryNotes)
	}
}

func TestReconcileActivityKeepsEvidenceAndUserApproval(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	ctx := t.Context()
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	tx, err := a.db.Begin(ctx)
	check(err)
	defer tx.Rollback(ctx)
	var connectionID string
	check(tx.QueryRow(ctx, `INSERT INTO connections(owner,provider) VALUES($1,'gmail') RETURNING id`, c.owner).Scan(&connectionID))
	var taskID string
	check(tx.QueryRow(ctx, `WITH mail AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'security-alert','mail','Security alert','Please review your recent activity.','',now(),'{"Thread":"security"}','security-revision')
 RETURNING owner,id
 ), inferred AS (
 INSERT INTO tasks(owner,title,description,dedup_key,origin,status,mail_actionable)
 VALUES($1,'review your recent activity','Security alert','mail:security','gmail','suggested',true)
 RETURNING owner,id
 ), evidence AS (
 INSERT INTO task_evidence(owner,task,source) SELECT inferred.owner,inferred.id,mail.id FROM inferred,mail
 ), drafts AS (
 INSERT INTO workflows(owner,goal,step_count,automatic,source,source_hash,created_at,approved_at)
 SELECT $1,v.goal,1,true,mail.id,'security-revision',now()+v.created,v.approved FROM mail,
 (VALUES ('False acknowledgment','-1 minute'::interval,NULL::timestamptz),
 ('Previously approved acknowledgment','-2 minutes',now()),
 ('Older duplicate','-3 minutes',NULL),('Most recent draft','-1 minute',NULL)) v(goal,created,approved)
 RETURNING id,owner,goal,source,approved_at
 ), steps AS (
 INSERT INTO runs(owner,workflow,workflow_step,connection,tool,payload,payload_hash,state)
 SELECT $1,d.id,1,$2,'email.draft',jsonb_build_object('thread',CASE WHEN d.goal IN('Older duplicate','Most recent draft') THEN 'real-thread' ELSE 'security' END),
 'draft',CASE WHEN d.approved_at IS NULL THEN 'approval' ELSE 'verified' END FROM drafts d
 ), suggestion AS (
 INSERT INTO proactive_suggestions(owner,key,provider,task,source,source_hash,reason,confidence,observed_at,workflow)
 SELECT d.owner,'known-false-positive','gmail',inferred.id,d.source,'security-revision','mail_reply',80,now(),d.id
 FROM drafts d,inferred WHERE d.goal='False acknowledgment'
 ) SELECT id FROM inferred`, c.owner, connectionID).Scan(&taskID))
	check(reconcileActivity(ctx, tx))
	check(reconcileActivity(ctx, tx))
	check(tx.Commit(ctx))

	var archived []struct{ ID, Status string }
	c.call("GET", "tasks?activity=history", nil, 200, &archived)
	if len(archived) != 1 || archived[0].ID != taskID || archived[0].Status != "historical_candidate" {
		t.Fatalf("mail inference did not move to task history: %+v", archived)
	}
	var detail struct {
		Evidence []struct{ Body string }
		History  []struct{ Reason string }
	}
	c.call("GET", "tasks/"+taskID, nil, 200, &detail)
	if len(detail.Evidence) != 1 || detail.Evidence[0].Body != "Please review your recent activity." || len(detail.History) != 1 || detail.History[0].Reason != archivedMailReason {
		t.Fatalf("original evidence or archival reason lost: %+v", detail)
	}
	var workflows []struct {
		Goal, State string
		Group       string `json:"activity_group"`
	}
	c.call("GET", "workflows", nil, 200, &workflows)
	want := map[string]string{
		"False acknowledgment": "history", "Previously approved acknowledgment": "history",
		"Older duplicate": "history", "Most recent draft": "approval",
	}
	if len(workflows) != len(want) {
		t.Fatalf("reconciliation discarded plans: %+v", workflows)
	}
	for _, w := range workflows {
		if w.Group != want[w.Goal] || (w.Goal == "Previously approved acknowledgment" && w.State != "completed") {
			t.Fatalf("incorrect archival of %+v", w)
		}
	}
}
