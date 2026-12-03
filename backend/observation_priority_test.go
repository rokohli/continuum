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
		{provider: "github", reason: "github_review", subject: "not prior", decision: "irrelevant", ratedAt: now},
		{provider: "github", reason: "github_review", subject: "current", decision: "irrelevant", ratedAt: now.Add(-time.Hour)},
		{provider: "github", reason: "github_review", subject: "a", decision: "useful", ratedAt: now.Add(-2 * time.Hour)},
		{provider: "github", reason: "github_review", subject: "a", decision: "useful", ratedAt: now.Add(-3 * time.Hour)},
		{provider: "github", reason: "github_review", subject: "b", decision: "useful", ratedAt: now.Add(-4 * time.Hour)},
	}
	if ranked := personalizeObservationPriorities(baseline, ratings); ranked[2].candidate.id != "routine review" || ranked[2].points != baseline[2].points {
		t.Fatalf("duplicate, same-subject, or contemporaneous labels created a preference: %+v", ranked)
	}
	ratings = append(ratings, observationRating{provider: "github", reason: "github_review", subject: "c", decision: "useful", ratedAt: now.Add(-5 * time.Hour)})
	ranked := personalizeObservationPriorities(baseline, ratings)
	if ranked[0].candidate.id != "upcoming deadline" || ranked[1].candidate.id != "routine review" || ranked[2].candidate.id != "routine file" ||
		ranked[1].points-baseline[2].points != 5 ||
		!slices.Contains(ranked[1].explanations, "Prior github ratings for this reason: 3 useful, 0 irrelevant (+5)") {
		t.Fatalf("strong evidence should break the routine tie without overtaking the deadline: %+v", ranked)
	}
	for i := range ratings {
		ratings[i].decision = "irrelevant"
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
	user.call("POST", "proactive/suggestions/"+ratingID, map[string]string{"decision": "irrelevant"}, 200, nil)
	checkAdjustment(0)
	// Advance the fixture's publication cutoff to compare the same candidates with later information.
	exec(`UPDATE proactive_suggestions SET shown_at=clock_timestamp() WHERE owner=$1 AND id=$2`, owner, ranked[1].candidate.id)
	checkAdjustment(0)
	user.call("POST", "proactive/suggestions/"+ratingID, map[string]string{"decision": "useful"}, 200, nil)
	checkAdjustment(1)
	user.call("POST", "proactive/suggestions/"+ratingID, map[string]string{"decision": "clear"}, 200, nil)
	checkAdjustment(1)
}
