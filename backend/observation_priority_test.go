package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func observationTestRatingRevision(user *testClient, id string) string {
	var ratings []struct {
		ID       string
		Revision string `json:"rating_revision"`
	}
	user.call("GET", "proactive/feedback", nil, 200, &ratings)
	for _, rating := range ratings {
		if rating.ID == id {
			return rating.Revision
		}
	}
	user.t.Fatalf("rating %s was not found", id)
	return ""
}

func observationTestCardRevision(user *testClient, id string) string {
	var briefing struct {
		Suggestions []struct {
			ID       string
			Revision string `json:"feedback_revision"`
		}
	}
	user.call("GET", "proactive/briefing", nil, 200, &briefing)
	for _, suggestion := range briefing.Suggestions {
		if suggestion.ID == id {
			return suggestion.Revision
		}
	}
	user.t.Fatalf("suggestion %s was not found", id)
	return ""
}

func TestObservationPriorityReadOnlyShadow(t *testing.T) {
	dsn, owner := os.Getenv("CONTINUUM_OBSERVATION_SHADOW_DSN"), os.Getenv("CONTINUUM_OBSERVATION_SHADOW_OWNER")
	if dsn == "" || !uuidRE.MatchString(owner) {
		t.Skip("set the authorized local shadow DSN and account ID")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("could not connect to the authorized local shadow database")
	}
	defer conn.Close(context.Background())
	start := time.Now()
	comparison, err := observationPrioritySnapshot(ctx, conn, owner)
	if err != nil {
		t.Fatal("could not read the observation trial snapshot")
	}
	for i, item := range comparison.contextual {
		t.Logf("baseline=%d shadow=%d reason=%s score=%d evidence=%s", item.baselineRank, i+1, item.candidate.reason, item.points, strings.Join(item.explanations, "; "))
	}
	for i, item := range comparison.personalized {
		prior := slices.IndexFunc(comparison.contextual, func(p observationPriority) bool { return p.candidate.id == item.candidate.id })
		t.Logf("contextual=%d personalized=%d reason=%s adjustment=%+d evidence=%s", prior+1, i+1, item.candidate.reason,
			item.points-comparison.contextual[prior].points, strings.Join(item.explanations, "; "))
	}
	t.Logf("compared=%d snapshot_and_rank_time=%s model_calls=0 model_tokens=0", len(comparison.contextual), time.Since(start))
}

func TestObservationPriorityRank(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	due := func(after time.Duration) *time.Time { due := now.Add(after); return &due }
	candidates := []observationPriorityCandidate{
		{id: "incidental due date", reason: "file_note", due: due(time.Hour), confidence: 80},
		{id: "schedule conflict", reason: "calendar_conflict", due: due(3 * time.Hour), confidence: 90},
		{id: "important blocked deadline", taskStatus: "blocked", taskPriority: 1, taskDue: due(48 * time.Hour), confidence: 100, unfinishedDependency: true},
		{id: "waiting commitment", taskStatus: "waiting", taskPriority: 2, confidence: 100},
		{id: "direct commitment", reason: "mail_commitment", confidence: 90},
		{id: "first tie", reason: "file_note", confidence: 80},
		{id: "second tie", reason: "file_note", confidence: 80},
	}
	ranked := rankObservationPriorities(candidates, now)
	want := []int{3, 2, 1, 4, 5, 6, 7}
	for i, item := range ranked {
		if item.baselineRank != want[i] || item.candidate.id != candidates[want[i]-1].id {
			t.Fatalf("rank %d: got %q in baseline position %d, want position %d", i+1, item.candidate.id, item.baselineRank, want[i])
		}
	}
	for _, explanation := range []string{"Confirmed commitment deadline is within 7 days", "Commitment is marked high priority", "A dependency remains unfinished", "Observation confidence 100/100"} {
		if !slices.Contains(ranked[0].explanations, explanation) {
			t.Fatalf("missing evidence %q in %v", explanation, ranked[0].explanations)
		}
	}
}

func TestObservationPersonalizationOrder(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	due := now.Add(time.Hour)
	candidates := []observationPriorityCandidate{
		{id: "routine file", provider: "files", reason: "file_note", confidence: 80, shownAt: now},
		{id: "routine review", provider: "github", reason: "github_review", subject: "current", confidence: 80, shownAt: now},
		{id: "upcoming deadline", provider: "files", reason: "file_note", confidence: 80, due: &due, shownAt: now},
	}
	baseline := rankObservationPriorities(candidates, now)
	ratings := []observationRating{
		{Provider: "github", Reason: "github_review", Subject: "not prior", Decision: "irrelevant", RatedAt: now},
		{Provider: "github", Reason: "github_review", Subject: "current", Decision: "irrelevant", RatedAt: now.Add(-time.Hour)},
		{Provider: "github", Reason: "github_review", Subject: "a", Decision: "useful", RatedAt: now.Add(-2 * time.Hour)},
		{Provider: "github", Reason: "github_review", Subject: "a", Decision: "useful", RatedAt: now.Add(-3 * time.Hour)},
		{Provider: "github", Reason: "github_review", Subject: "b", Decision: "useful", RatedAt: now.Add(-4 * time.Hour)},
	}
	if ranked := personalizeObservationPriorities(baseline, ratings); ranked[2].candidate.id != "routine review" || ranked[2].points != baseline[2].points {
		t.Fatalf("duplicate, same-subject, or contemporaneous labels created a preference: %+v", ranked)
	}
	ratings = append(ratings, observationRating{Provider: "github", Reason: "github_review", Subject: "c", Decision: "useful", RatedAt: now.Add(-5 * time.Hour)})
	ranked := personalizeObservationPriorities(baseline, ratings)
	if ranked[0].candidate.id != "upcoming deadline" || ranked[1].candidate.id != "routine review" || ranked[2].candidate.id != "routine file" ||
		ranked[1].points-baseline[2].points != 5 ||
		!slices.Contains(ranked[1].explanations, "Prior github ratings for this reason: 3 useful, 0 irrelevant (+5)") {
		t.Fatalf("strong evidence should break the routine tie without overtaking the deadline: %+v", ranked)
	}
	for i := range ratings {
		ratings[i].Decision = "irrelevant"
	}
	ranked = personalizeObservationPriorities(baseline, ratings)
	if ranked[2].candidate.id != "routine review" || ranked[2].points-baseline[2].points != -5 {
		t.Fatalf("independent negative ratings did not reduce the score: %+v", ranked)
	}
}

func TestObservationPrioritySnapshot(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	owner := user.owner
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := a.db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO proactive_monitor(owner,config) VALUES($1,'{"enabled":true,"observationTrial":true,"sources":["tasks"],"confidence":75}')`, owner)
	exec(`INSERT INTO tasks(owner,title,status,priority,due_at) VALUES
 ($1,'Routine due soon','open',3,now()+interval '1 hour'),
 ($1,'Important blocker','blocked',1,now()+interval '2 days'),
 ($1,'Old source observation','open',1,now()+interval '1 hour'),
 ($1,'Already resolved','open',1,now()+interval '1 hour'),
 ($1,'Low confidence noise','open',1,now()+interval '1 hour'),
 ($1,'Not shown','open',1,now()+interval '1 hour')`, owner)
	exec(`INSERT INTO proactive_suggestions(owner,key,provider,task,reason,confidence,due_at,observed_at,shown_at,observation_trial,expires_at,trial_feedback)
 SELECT owner,title,'tasks',id,CASE WHEN status='blocked' THEN 'task_blocked' ELSE 'task_due' END,
 CASE WHEN title='Low confidence noise' THEN 60 ELSE 100 END,due_at,now(),CASE WHEN title<>'Not shown' THEN now() END,true,
 CASE WHEN title='Old source observation' THEN now()-interval '1 day' END,
 CASE WHEN title='Already resolved' THEN 'resolved' ELSE '' END FROM tasks WHERE owner=$1`, owner)
	exec(`INSERT INTO proactive_suggestions(owner,key,provider,task,reason,confidence,due_at,observed_at,shown_at,observation_trial)
 SELECT owner,'same commitment','tasks',id,'task_due',100,due_at,now(),now(),true FROM tasks WHERE owner=$1 AND title='Important blocker'`, owner)
	conn, err := a.db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	comparison, err := observationPrioritySnapshot(ctx, conn.Conn(), owner)
	if err != nil {
		t.Fatal(err)
	}
	ranked := comparison.contextual
	if len(ranked) != 2 || ranked[0].baselineRank != 2 || ranked[0].candidate.reason != "task_blocked" || ranked[1].baselineRank != 1 || ranked[1].candidate.reason != "task_due" {
		t.Fatalf("expected the high priority blocker before the routine deadline, with one row per task and stale, resolved, noisy and unpublished rows excluded: %+v", ranked)
	}
	var preview []struct {
		Title                              string
		Baseline, Contextual, Personalized int
		Explanations                       []string
	}
	user.call("GET", "proactive/priority-preview", nil, 200, &preview)
	if len(preview) != 2 || preview[0].Title != "Important blocker" || preview[0].Baseline != 2 ||
		preview[0].Contextual != 1 || preview[0].Personalized != 1 || len(preview[0].Explanations) == 0 {
		t.Fatalf("unexpected ranking preview: %+v", preview)
	}
	register(t, a).call("GET", "proactive/priority-preview", nil, 200, &preview)
	if len(preview) != 0 {
		t.Fatalf("ranking preview exposed another owner's observations: %+v", preview)
	}

	exec(`INSERT INTO tasks(owner,title,status) SELECT $1,title,'open' FROM unnest($2::text[]) title`, owner,
		[]string{"Rated one", "Rated two", "Rated three", "Resolved rating", "Ignored rating", "Legacy rating", "Later rating"})
	exec(`INSERT INTO proactive_suggestions(owner,key,provider,task,reason,confidence,observed_at,shown_at,observation_trial,expires_at,trial_feedback,trial_feedback_at)
 SELECT owner,title,'tasks',id,'task_due',100,now()-interval '7 days',now()-interval '7 days',true,now()-interval '1 day',
 CASE WHEN title='Resolved rating' THEN 'resolved' WHEN title='Ignored rating' THEN '' WHEN title='Later rating' THEN 'irrelevant' ELSE 'useful' END,
 CASE WHEN title='Later rating' THEN now() WHEN title NOT IN('Ignored rating','Legacy rating') THEN now()-interval '6 days' END
 FROM tasks WHERE owner=$1 AND (title LIKE 'Rated %' OR title IN('Resolved rating','Ignored rating','Legacy rating','Later rating'))`, owner)
	var ratingID string
	if err := a.db.QueryRow(ctx, `SELECT id FROM proactive_suggestions WHERE owner=$1 AND key='Rated one'`, owner).Scan(&ratingID); err != nil {
		t.Fatal(err)
	}
	checkAdjustment := func(want int) {
		t.Helper()
		comparison, err := observationPrioritySnapshot(ctx, conn.Conn(), owner)
		if err != nil {
			t.Fatal(err)
		}
		if len(comparison.contextual) != 2 || len(comparison.personalized) != 2 ||
			comparison.contextual[1].candidate.id != ranked[1].candidate.id || comparison.contextual[1].points != ranked[1].points ||
			comparison.personalized[1].candidate.id != ranked[1].candidate.id ||
			comparison.personalized[1].points-comparison.contextual[1].points != want {
			t.Fatalf("expected adjustment %+d on the unchanged candidate set: %+v", want, comparison)
		}
	}
	checkAdjustment(5)
	user.call("POST", "proactive/suggestions/"+ratingID, map[string]string{"decision": "irrelevant", "ratingRevision": observationTestRatingRevision(user, ratingID)}, 200, nil)
	checkAdjustment(0)
	// Advance the fixture's publication cutoff to compare the same candidates with later information.
	exec(`UPDATE proactive_suggestions SET shown_at=clock_timestamp() WHERE owner=$1 AND id=$2`, owner, ranked[1].candidate.id)
	checkAdjustment(0)
	user.call("POST", "proactive/suggestions/"+ratingID, map[string]string{"decision": "useful", "ratingRevision": observationTestRatingRevision(user, ratingID)}, 200, nil)
	checkAdjustment(1)
	user.call("POST", "proactive/suggestions/"+ratingID, map[string]string{"decision": "clear", "ratingRevision": observationTestRatingRevision(user, ratingID)}, 200, nil)
	checkAdjustment(1)
}

func TestHomeFeedbackRankingIsOptInAndPreservesTrial(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	other := register(t, a)
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := a.db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	p := defaultProactive()
	p.Enabled, p.Sources = true, []string{"tasks"}
	user.call("PUT", "proactive/settings", p, 200, nil)
	exec(`INSERT INTO tasks(owner,title,status,priority,updated_at,due_at) VALUES
 ($1,'Deadline','open',1,now(),now()+interval '1 hour'),
 ($1,'Usual first','open',1,now(),NULL),
 ($1,'Supported by feedback','open',3,now()-interval '9 days',NULL),
 ($1,'Rated one','open',1,now(),NULL),
 ($1,'Rated two','open',1,now(),NULL),
 ($1,'Rated three','open',1,now(),NULL),
 ($2,'Other owner rating','open',1,now(),NULL)`, user.owner, other.owner)
	exec(`INSERT INTO proactive_suggestions(owner,key,provider,task,reason,confidence,due_at,observed_at,shown_at)
 SELECT owner,title,'tasks',id,CASE WHEN title='Deadline' THEN 'task_due' WHEN title='Usual first' THEN 'task_priority' ELSE 'task_stalled' END,
        100,due_at,now()-interval '1 day',now()-interval '1 day'
 FROM tasks WHERE owner=$1 AND title IN('Deadline','Usual first','Supported by feedback')`, user.owner)
	// Set deterministic baseline order for the undated, equally confident pair.
	exec(`UPDATE proactive_suggestions SET id=CASE key
 WHEN 'Usual first' THEN '00000000-0000-4000-8000-000000000001'::uuid
 ELSE '00000000-0000-4000-8000-000000000002'::uuid END
 WHERE owner=$1 AND key IN('Usual first','Supported by feedback')`, user.owner)
	exec(`INSERT INTO proactive_suggestions(owner,key,provider,task,reason,confidence,observed_at,shown_at,observation_trial,trial_feedback,trial_feedback_at)
 SELECT owner,title,'tasks',id,'task_stalled',100,now()-interval '9 days',now()-interval '9 days',true,'useful',now()-interval '8 days'
 FROM tasks WHERE (owner=$1 AND title LIKE 'Rated %') OR (owner=$2 AND title='Other owner rating')`, user.owner, other.owner)
	exec(`WITH c AS (
 INSERT INTO connections(owner,provider,account) VALUES($1,'files','fixture') RETURNING owner,id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT owner,id,'rated.md','local_file','Rated evidence','','',now(),'{}','revision' FROM c RETURNING owner,id
 ), t AS (
 UPDATE tasks SET origin='files' WHERE owner=$1 AND title='Rated one' RETURNING owner,id
 ) INSERT INTO task_evidence(owner,task,source) SELECT t.owner,t.id,s.id FROM t JOIN s USING(owner)`, user.owner)
	p.Sources = []string{"tasks", "files"}
	user.call("PUT", "proactive/settings", p, 200, nil)
	read := func(want []string, rank int) {
		t.Helper()
		var briefing struct {
			Suggestions []struct {
				Title    string
				Baseline int    `json:"baseline_rank"`
				Reason   string `json:"ranking_reason"`
			}
		}
		user.call("GET", "proactive/briefing", nil, 200, &briefing)
		var titles []string
		for i, item := range briefing.Suggestions {
			titles = append(titles, item.Title)
			if rank != 0 && i == rank-1 {
				if item.Baseline != 3 || !strings.Contains(item.Reason, "3 useful, 0 irrelevant") {
					t.Fatalf("expected baseline comparison and supporting ratings: %+v", item)
				}
			} else if item.Baseline != 0 || item.Reason != "" {
				t.Fatalf("unexpected personalization evidence: %+v", item)
			}
		}
		if !slices.Equal(titles, want) {
			t.Fatalf("order = %v, want %v", titles, want)
		}
	}
	baseline := []string{"Deadline", "Usual first", "Supported by feedback"}
	read(baseline, 0)
	p.PersonalizeHome = true
	user.call("PUT", "proactive/settings", p, 200, nil)
	read([]string{"Deadline", "Supported by feedback", "Usual first"}, 2)
	exec(`UPDATE connections SET status='disconnected' WHERE owner=$1 AND provider='files'`, user.owner)
	read(baseline, 0)
	exec(`UPDATE connections SET status='connected' WHERE owner=$1 AND provider='files'`, user.owner)
	read([]string{"Deadline", "Supported by feedback", "Usual first"}, 2)

	var ratingID string
	if err := a.db.QueryRow(ctx, `SELECT id FROM proactive_suggestions WHERE owner=$1 AND key='Rated one'`, user.owner).Scan(&ratingID); err != nil {
		t.Fatal(err)
	}
	user.call("POST", "proactive/suggestions/"+ratingID, map[string]string{"decision": "clear", "ratingRevision": observationTestRatingRevision(user, ratingID)}, 200, nil)
	read(baseline, 0) // Two ratings plus the other owner's rating do not qualify.
	exec(`UPDATE proactive_suggestions SET trial_feedback='useful',trial_feedback_at=now() WHERE id=$1`, ratingID)
	read(baseline, 0) // A later rating does not influence an earlier suggestion.
	exec(`UPDATE proactive_suggestions SET trial_feedback_at=now()-interval '8 days' WHERE id=$1`, ratingID)
	p.PersonalizeHome = false
	user.call("PUT", "proactive/settings", p, 200, nil)
	read(baseline, 0)

	exec(`UPDATE proactive_suggestions SET observation_trial=true WHERE owner=$1 AND key IN ('Deadline','Usual first','Supported by feedback')`, user.owner)
	p.ObservationTrial = true
	user.call("PUT", "proactive/settings", p, 200, nil)
	read(baseline, 0)
	p.PersonalizeHome = true
	user.call("PUT", "proactive/settings", p, 200, nil)
	read(baseline, 0)
}

func TestObservationFeedbackExcludesRevokedEvidence(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	p := defaultProactive()
	p.Enabled, p.Sources = true, []string{"files"}
	user.call("PUT", "proactive/settings", p, 200, nil)
	var source, connection string
	err := a.db.QueryRow(ctx, `WITH c AS (
 INSERT INTO connections(owner,provider,account) VALUES($1,'files','fixture') RETURNING owner,id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT owner,id,'note.md','local_file','Note','','',now(),'{}','revision' FROM c RETURNING owner,id,connection
 ), rating AS (
 INSERT INTO proactive_suggestions(owner,key,provider,source,source_hash,reason,confidence,observed_at,shown_at,observation_trial,trial_feedback,trial_feedback_at)
 SELECT owner,'previous note','files',id,'revision','file_note',100,now()-interval '2 days',now()-interval '2 days',true,'useful',now()-interval '1 day' FROM s
 ) SELECT id,connection FROM s`, user.owner).Scan(&source, &connection)
	if err != nil {
		t.Fatal(err)
	}
	assertLearnable := func(want int) {
		t.Helper()
		var count int
		err := a.db.QueryRow(ctx, "SELECT count(*) FROM ("+observationRatingRows+") ratings", user.owner).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("learnable ratings = %d, want %d: %v", count, want, err)
		}
	}
	assertLearnable(1)
	p.Sources = []string{"tasks"}
	user.call("PUT", "proactive/settings", p, 200, nil)
	assertLearnable(0)
	p.Sources = []string{"files"}
	user.call("PUT", "proactive/settings", p, 200, nil)
	assertLearnable(1)
	if _, err := a.db.Exec(ctx, "UPDATE connections SET status='disconnected' WHERE owner=$1 AND id=$2", user.owner, connection); err != nil {
		t.Fatal(err)
	}
	assertLearnable(0)
	if _, err := a.db.Exec(ctx, "UPDATE connections SET status='connected' WHERE owner=$1 AND id=$2", user.owner, connection); err != nil {
		t.Fatal(err)
	}
	assertLearnable(1)
	user.call("DELETE", "sources/"+source, nil, 200, nil)
	assertLearnable(0)
	var history []struct {
		Rating string `json:"trial_feedback"`
	}
	user.call("GET", "proactive/feedback", nil, 200, &history)
	if len(history) != 1 || history[0].Rating != "useful" {
		t.Fatalf("revoking the source should preserve editable rating metadata: %+v", history)
	}
}

func TestRecommendationAndRankingRequireEveryEvidenceSource(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	p := defaultProactive()
	p.Enabled, p.Sources = true, []string{"calendar", "tasks"}
	user.call("PUT", "proactive/settings", p, 200, nil)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := a.db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO connections(owner,provider,account) VALUES ($1,'calendar','fixture')`, user.owner)
	exec(`INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT owner,id,calendar,'event',calendar,'','',now(),'{}','original-'||calendar FROM connections
 CROSS JOIN (VALUES ('primary'),('secondary')) AS fixture(calendar) WHERE owner=$1`, user.owner)
	exec(`INSERT INTO tasks(owner,title,origin,status,priority) VALUES($1,'Derived priority','calendar','open',1),($1,'Manual priority','manual','open',1)`, user.owner)
	exec(`INSERT INTO task_evidence(owner,task,source)
 SELECT t.owner,t.id,s.id FROM tasks t JOIN sources s ON s.owner=t.owner AND s.remote_id='secondary'
 WHERE t.owner=$1 AND t.title='Derived priority'`, user.owner)
	exec(`INSERT INTO proactive_suggestions(owner,key,provider,source,related,source_hash,related_hash,reason,confidence,due_at,observed_at,shown_at,observation_trial,trial_feedback,trial_feedback_at)
 SELECT s.owner,'conflict','calendar',s.id,r.id,s.content_hash,r.content_hash,'calendar_conflict',95,now()+interval '1 hour',
 now()-interval '2 days',now()-interval '2 days',true,'useful',now()-interval '1 day'
 FROM sources s JOIN sources r ON r.owner=s.owner AND r.remote_id='secondary'
 WHERE s.owner=$1 AND s.remote_id='primary'`, user.owner)
	exec(`INSERT INTO proactive_suggestions(owner,key,provider,task,reason,confidence,observed_at,shown_at,observation_trial,trial_feedback,trial_feedback_at)
 SELECT owner,title,'tasks',id,'task_priority',100,now()-interval '2 days',now()-interval '2 days',true,'useful',now()-interval '1 day'
 FROM tasks WHERE owner=$1`, user.owner)
	p.ObservationTrial = true
	user.call("PUT", "proactive/settings", p, 200, nil)
	check := func(wantCards, wantRatings int) {
		t.Helper()
		var briefing struct{ Suggestions []struct{ Title string } }
		user.call("GET", "proactive/briefing", nil, 200, &briefing)
		var ratings int
		err := a.db.QueryRow(ctx, "SELECT count(*) FROM ("+observationRatingRows+") evidence", user.owner).Scan(&ratings)
		if err != nil || len(briefing.Suggestions) != wantCards || ratings != wantRatings {
			t.Fatalf("cards=%+v (%d wanted), ratings=%d (%d wanted): %v", briefing.Suggestions, wantCards, ratings, wantRatings, err)
		}
		if wantCards == 1 && briefing.Suggestions[0].Title != "Manual priority" {
			t.Fatalf("independent manual recommendation was lost: %+v", briefing.Suggestions)
		}
	}
	check(3, 3)
	exec(`UPDATE sources SET content_hash='changed' WHERE owner=$1 AND remote_id='secondary'`, user.owner)
	check(2, 2)
	exec(`UPDATE sources SET content_hash='original-secondary' WHERE owner=$1 AND remote_id='secondary'`, user.owner)
	exec(`UPDATE connections SET status='disconnected' WHERE owner=$1 AND provider='calendar'`, user.owner)
	check(1, 1)
	exec(`UPDATE connections SET status='connected' WHERE owner=$1 AND provider='calendar'`, user.owner)
	check(3, 3)
	var secondary string
	if err := a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND remote_id='secondary'`, user.owner).Scan(&secondary); err != nil {
		t.Fatal(err)
	}
	user.call("DELETE", "sources/"+secondary, nil, 200, nil)
	check(1, 1)
	var history []struct{ ID string }
	user.call("GET", "proactive/feedback", nil, 200, &history)
	if len(history) != 3 {
		t.Fatalf("feedback audit was lost: %+v", history)
	}
}

func TestRecommendationIgnoresDisconnectedClosure(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	p := defaultProactive()
	p.Enabled, p.Sources = true, []string{"gmail", "github"}
	user.call("PUT", "proactive/settings", p, 200, nil)
	ctx := t.Context()
	_, err := a.db.Exec(ctx, `WITH connections_fixture AS (
 INSERT INTO connections(owner,provider) VALUES($1,'gmail'),($1,'github') RETURNING owner,id,provider
 ), sources_fixture AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT owner,id,provider,CASE WHEN provider='gmail' THEN 'mail' ELSE 'issue' END,
 provider,'','',now(),'{"State":"closed"}','fixture' FROM connections_fixture RETURNING owner,id,remote_id
 ), task_fixture AS (
 INSERT INTO tasks(owner,title,status) VALUES($1,'Review request','open') RETURNING owner,id
 ), links AS (
 INSERT INTO task_evidence(owner,task,source) SELECT t.owner,t.id,s.id FROM task_fixture t
 JOIN sources_fixture s USING(owner) WHERE s.remote_id='github'
 )
 INSERT INTO proactive_suggestions(owner,key,provider,source,task,source_hash,reason,confidence,observed_at,shown_at)
 SELECT t.owner,'mail','gmail',s.id,t.id,'fixture','mail_reply',100,now(),now() FROM task_fixture t
 JOIN sources_fixture s USING(owner) WHERE s.remote_id='gmail'`, user.owner)
	if err != nil {
		t.Fatal(err)
	}
	count := func(want int) {
		t.Helper()
		var briefing struct{ Suggestions []struct{ Title string } }
		user.call("GET", "proactive/briefing", nil, 200, &briefing)
		if len(briefing.Suggestions) != want {
			t.Fatalf("recommendations: %+v, want %d", briefing.Suggestions, want)
		}
	}
	count(0)
	_, err = a.db.Exec(ctx, `UPDATE connections SET status='disconnected' WHERE owner=$1 AND provider='github'`, user.owner)
	if err != nil {
		t.Fatal(err)
	}
	count(1)
}
