//go:build linux

package main

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestObservationTrialEvaluation(t *testing.T) {
	f := newPersonalFixture(t)
	ctx, c := t.Context(), f.user
	f.connection("github", "", []string{"org/repo"})
	f.deferProviderSync()
	now := time.Now().UTC().Truncate(time.Second)
	p := defaultProactive()
	p.Enabled, p.ObservationTrial, p.DailyLimit, p.ObservationBatch = true, true, 20, 10
	p.QuietStart, p.QuietEnd = "", ""
	p.Sources = []string{"gmail", "github", "calendar", "files"}
	p.Prepare = true
	c.call("PUT", "proactive/settings", p, 400, nil)
	p.Prepare = false
	c.call("PUT", "proactive/settings", p, 200, nil)

	request := proactiveMail("direct", "direct", "Could you review the plan by tomorrow?\nProject: Atlas", now.Add(-time.Hour))
	promise := proactiveMail("promise", "promise", "I will submit the plan by tomorrow.", now.Add(-time.Hour))
	promise.Meta.Outbound = true
	sent := proactiveMail("sent", "sent", "Could you approve the plan?", now.Add(-72*time.Hour))
	sent.Meta.Outbound = true
	bulk := proactiveMail("bulk", "bulk", "Please review the plan.", now)
	bulk.Meta.SkipMailSuggestions = true
	f.proactiveIngest("gmail", request, promise, sent, bulk,
		proactiveMail("optional", "optional", "Please review if you are interested.", now),
		proactiveMail("old", "old", "Please review this.", now.AddDate(0, 0, -9)),
		proactiveMail("quote", "quote", "For reference.\n> Please approve this now.", now))
	blocker := source{ID: "issue", Kind: "issue", Title: "Build failure", Body: "BLOCKED: Waiting for signing keys.", At: now,
		Meta: metadata{Repository: "org/repo", Number: "11", State: "open", Assigned: true}}
	noise := blocker
	noise.ID, noise.Meta.Number, noise.Meta.Assigned = "unassigned", "12", false
	f.proactiveIngest("github", blocker, noise)
	event := func(id, title string, start time.Time) source {
		return source{ID: id, Kind: "event", Title: title, At: start, Meta: metadata{Calendar: "primary",
			State: "confirmed", Start: start.Format(time.RFC3339), End: start.Add(time.Hour).Format(time.RFC3339)}}
	}
	meeting := event("planning", "Planning", now.Add(time.Hour))
	overlap := event("review", "Review", now.Add(90*time.Minute))
	f.proactiveIngest("calendar", meeting, overlap, event("deadline", "Deadline: submit application", now.Add(48*time.Hour)),
		event("ordinary", "Lunch", now.Add(72*time.Hour)))
	file := func(id, body string) source {
		return source{ID: id, Kind: "local_file", Title: id, Body: body, At: now, Meta: metadata{FileProject: "Atlas", FilePath: "work/" + id + ".md", FileHash: "fixture"}}
	}
	checklist := file("Checklist", "- [ ] Review the draft by tomorrow.")
	f.proactiveIngest("files", checklist, file("Release notes", "BLOCKED: Resolve signing by tomorrow."),
		file("Reference", "~~~\nTODO: a code example\n~~~\n> BLOCKED: Old quote\n- [x] Already done."))
	f.proactiveScan()
	var first, metrics map[string]float64
	c.call("GET", "proactive/metrics", nil, 200, &first)
	if first["trialInspected"] != 10 {
		t.Fatalf("expected the configured first batch limit: %v", first)
	}
	f.proactiveScan()
	type itemView struct {
		proactiveTestSuggestion
		Title, Project string
		Trial          bool   `json:"observation_trial"`
		PriorSchedule  string `json:"prior_schedule"`
	}
	var b struct{ Suggestions []itemView }
	c.call("GET", "proactive/briefing", nil, 200, &b)
	expected := map[string]string{"mail_reply": "Atlas", "mail_commitment": "", "mail_followup": "", "github_blocker": "org/repo",
		"calendar_deadline": "", "calendar_conflict": "", "file_note": "Atlas", "file_blocker": "Atlas"}
	seen := map[string]string{}
	ids := map[string]string{}
	for _, item := range b.Suggestions {
		if item.Source == "" || item.ID == "" || item.Workflow != "" || !item.Trial || ids[item.Reason] != "" {
			t.Fatalf("observation lacked unique identity, evidence or trial isolation: %+v", item)
		}
		if item.Reason == "calendar_conflict" && item.Related == "" {
			t.Fatal("conflict needs both sources")
		}
		seen[item.Reason], ids[item.Reason] = item.Project, item.ID
	}
	if !maps.Equal(seen, expected) {
		t.Fatalf("labeled baseline: expected %v, got %v", expected, seen)
	}
	for _, item := range b.Suggestions {
		if item.Reason == "file_note" {
			c.call("POST", "workflows", workflowInput{Goal: "Reserve trial time", Source: item.Source,
				Suggestion: item.ID, Steps: []workflowStepInput{eventStep()}}, 409, nil)
		}
	}
	t.Logf("labeled baseline: %d correct observations, 8 expected, 8 surfaced, 8/8 project outcomes including 4 abstentions", len(seen))

	// Emulate a reclaimed monitor lease and source-event redelivery before publication.
	_, err := f.a.db.Exec(ctx, "UPDATE proactive_monitor SET next_scan=now() WHERE owner=$1", c.owner)
	f.check(err)
	f.check(f.a.schedule(ctx))
	_, err = f.a.db.Exec(ctx, `UPDATE jobs SET lease_until=now()-interval '1 second',lease_token=gen_random_uuid(),attempts=1
 WHERE owner=$1 AND kind='proactive' AND active`, c.owner)
	f.check(err)
	_, err = f.a.db.Exec(ctx, `INSERT INTO source_events(owner,source,content_hash)
 SELECT owner,id,content_hash FROM sources WHERE owner=$1 AND remote_id='direct'`, c.owner)
	f.check(err)
	restarted := *f.a
	f.check(restarted.workOne(ctx))
	c.call("GET", "proactive/metrics", nil, 200, &metrics)
	if metrics["trialShown"] != 8 || metrics["trialDuplicates"] < 1 || metrics["proposals"] != 0 ||
		metrics["modelCalls"] != 0 || metrics["modelTokens"] != 0 || metrics["trialInspected"] != 17 {
		t.Fatalf("recovery, dedup or budget mismatch: %v", metrics)
	}
	t.Logf("replay and recovery: %v", metrics)
	reply := proactiveMail("response", "direct", "Reviewed and sent.", now)
	reply.Meta.Outbound = true
	f.proactiveIngest("gmail", reply)
	blocker.Meta.State = "closed"
	f.proactiveIngest("github", blocker)
	checklist.Body = "- [x] Review the draft by tomorrow."
	f.proactiveIngest("files", checklist)
	moved := event("review", "Review", now.Add(5*time.Hour))
	f.proactiveIngest("calendar", moved)
	for _, item := range proactiveRead(c).Suggestions {
		if slices.Contains([]string{"mail_reply", "github_blocker", "file_note", "calendar_conflict"}, item.Reason) {
			t.Fatalf("resolved evidence remained visible before the next scan: %+v", item)
		}
	}
	f.proactiveScan()
	c.call("GET", "proactive/briefing", nil, 200, &b)
	for _, item := range b.Suggestions {
		if item.Reason == "calendar_moved" && item.PriorSchedule == overlap.Meta.Start {
			ids[item.Reason] = item.ID
		}
	}
	if ids["calendar_moved"] == "" || len(b.Suggestions) != 5 {
		t.Fatalf("expected four remaining observations and one schedule change: %+v", b.Suggestions)
	}
	// A cosmetic edit updates evidence without creating a new briefing item.
	moved.Body = "Room 101."
	f.proactiveIngest("calendar", moved)
	f.proactiveScan()
	c.call("GET", "proactive/briefing", nil, 200, &b)
	if !slices.ContainsFunc(b.Suggestions, func(item itemView) bool { return item.Reason == "calendar_moved" && item.ID == ids["calendar_moved"] }) {
		t.Fatal("schedule change lost identity after a cosmetic edit")
	}
	moveID := ids["calendar_moved"]
	oldMove := observationTestCardRevision(c, moveID)
	detour := moved
	detour.At = moved.At.Add(time.Hour)
	detour.Meta.Start, detour.Meta.End = detour.At.Format(time.RFC3339), detour.At.Add(time.Hour).Format(time.RFC3339)
	f.proactiveIngest("calendar", detour, moved)
	if observationTestCardRevision(c, moveID) == oldMove {
		t.Fatal("returning to the same start did not invalidate the earlier move card")
	}
	c.call("POST", "proactive/suggestions/"+moveID, map[string]string{"decision": "false_positive", "revision": oldMove}, 409, nil)

	c.call("POST", "proactive/suggestions/"+ids["mail_commitment"], map[string]string{"decision": "accept"}, 409, nil)
	c.call("POST", "proactive/suggestions/"+ids["mail_commitment"], map[string]string{"decision": "useful", "revision": observationTestCardRevision(c, ids["mail_commitment"])}, 200, nil)
	c.call("POST", "proactive/suggestions/"+ids["mail_followup"], map[string]string{"decision": "resolved", "revision": observationTestCardRevision(c, ids["mail_followup"])}, 200, nil)
	var status string
	f.check(f.a.db.QueryRow(ctx, "SELECT status FROM tasks WHERE owner=$1 AND dedup_key='mail:sent'", c.owner).Scan(&status))
	if status != "waiting" {
		t.Fatalf("trial feedback modified the Open Loop: %s", status)
	}
	c.call("POST", "proactive/suggestions/"+ids["calendar_moved"], map[string]string{"decision": "false_positive", "revision": observationTestCardRevision(c, ids["calendar_moved"])}, 200, nil)
	c.call("POST", "proactive/suggestions/"+ids["calendar_deadline"], map[string]string{"decision": "irrelevant", "revision": observationTestCardRevision(c, ids["calendar_deadline"])}, 200, nil)
	_, err = f.a.db.Exec(ctx, "UPDATE proactive_suggestions SET expires_at=now()-interval '1 second' WHERE owner=$1 AND reason='file_blocker'", c.owner)
	f.check(err)
	if remaining := proactiveRead(c).Suggestions; len(remaining) != 1 || remaining[0].Reason != "mail_commitment" {
		t.Fatalf("feedback and expiry did not suppress observations: %+v", remaining)
	}
	c.call("GET", "proactive/metrics", nil, 200, &metrics)
	if metrics["trialUseful"] != 1 || metrics["trialIncorrect"] != 1 || metrics["trialResolved"] != 1 || metrics["trialIrrelevant"] != 1 ||
		metrics["proposals"] != 0 || f.writes != 0 || f.drafts != 0 {
		t.Fatalf("trial feedback or safety mismatch: %v", metrics)
	}
	t.Logf("final: %v", metrics)
	originalShown := metrics["trialShown"]

	type rating struct {
		ID, Title string
		Decision  string    `json:"trial_feedback"`
		ShownAt   time.Time `json:"shown_at"`
	}
	var ratings []rating
	c.call("GET", "proactive/feedback", nil, 200, &ratings)
	if len(ratings) != 4 {
		t.Fatalf("expected four ratings including hidden observations: %+v", ratings)
	}
	followup := ids["mail_followup"]
	index := slices.IndexFunc(ratings, func(r rating) bool { return r.ID == followup })
	if index < 0 || ratings[index].Decision != "resolved" || ratings[index].Title == "" {
		t.Fatalf("missing prior rating or title: %+v", ratings)
	}
	originalShownAt := ratings[index].ShownAt
	other := register(t, f.a)
	other.call("GET", "proactive/feedback", nil, 200, &ratings)
	if len(ratings) != 0 {
		t.Fatalf("another user could inspect ratings: %+v", ratings)
	}
	path := "proactive/suggestions/" + followup
	other.call("POST", path, map[string]string{"decision": "clear"}, 409, nil)
	c.call("POST", path, map[string]string{"decision": "useful", "ratingRevision": observationTestRatingRevision(c, followup)}, 200, nil)
	c.call("GET", "proactive/feedback", nil, 200, &ratings)
	if !slices.ContainsFunc(ratings, func(r rating) bool {
		return r.ID == followup && r.Decision == "useful" && r.ShownAt.Equal(originalShownAt)
	}) {
		t.Fatalf("correction lost the original observation: %+v", ratings)
	}
	c.call("POST", path, map[string]string{"decision": "clear", "ratingRevision": observationTestRatingRevision(c, followup)}, 200, nil)
	c.call("GET", "proactive/feedback", nil, 200, &ratings)
	if len(ratings) != 3 || slices.ContainsFunc(ratings, func(r rating) bool { return r.ID == followup }) {
		t.Fatalf("cleared rating remained visible: %+v", ratings)
	}
	deadline := ids["calendar_deadline"]
	_, err = f.a.db.Exec(ctx, "UPDATE proactive_suggestions SET expires_at=now() WHERE owner=$1 AND id=$2", c.owner, deadline)
	f.check(err)
	c.call("POST", "proactive/suggestions/"+deadline, map[string]string{"decision": "clear", "ratingRevision": observationTestRatingRevision(c, deadline)}, 200, nil)
	var want, got []string
	for _, item := range b.Suggestions {
		if item.ID == followup || item.Reason == "mail_commitment" {
			want = append(want, item.ID)
		}
	}
	for _, item := range proactiveRead(c).Suggestions {
		got = append(got, item.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("current observation order did not recover, or expired evidence returned: got %v, want %v", got, want)
	}
	c.call("GET", "proactive/metrics", nil, 200, &metrics)
	f.check(f.a.db.QueryRow(ctx, "SELECT status FROM tasks WHERE owner=$1 AND dedup_key='mail:sent'", c.owner).Scan(&status))
	if metrics["trialShown"] != originalShown || status != "waiting" {
		t.Fatalf("correction republished an observation or changed its task: %v, %s", metrics, status)
	}
}

func TestObservationCalendarResetKeepsCurrentEvidence(t *testing.T) {
	f := newPersonalFixture(t)
	ctx, c := t.Context(), f.user
	f.deferProviderSync()
	start := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
	end := start.Add(time.Hour).Format(time.RFC3339)
	event := source{ID: "primary:keep", Kind: "event", Title: "Deadline: final approval", At: start, Meta: metadata{
		Calendar: "primary", State: "confirmed", Start: start.Format(time.RFC3339), End: end}}
	stale := event
	stale.ID, stale.Title, stale.At = "primary:remove", "Deadline: obsolete", start.Add(2*time.Hour)
	stale.Meta.Start, stale.Meta.End = stale.At.Format(time.RFC3339), stale.At.Add(time.Hour).Format(time.RFC3339)
	f.proactiveIngest("calendar", event, stale)
	p := defaultProactive()
	p.Enabled, p.ObservationTrial, p.QuietStart, p.QuietEnd = true, true, "", ""
	p.Sources = []string{"calendar"}
	c.call("PUT", "proactive/settings", p, 200, nil)
	f.proactiveScan()
	initial := proactiveRead(c).Suggestions
	if len(initial) != 2 {
		t.Fatalf("expected two initial deadlines: %+v", initial)
	}
	calendar := 0
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "www.googleapis.com" {
			t.Fatalf("unexpected provider operation: %s %s", r.Method, r.URL.Host)
		}
		calendar++
		if r.URL.Query().Get("syncToken") == "expired" {
			return respond(410, "{}"), nil
		}
		return respond(200, fmt.Sprintf(`{"items":[{"id":"keep","summary":%q,"status":"confirmed","start":{"dateTime":%q},"end":{"dateTime":%q}}],"nextSyncToken":"fresh"}`,
			event.Title, event.Meta.Start, end)), nil
	})
	_, err := f.a.db.Exec(ctx, `UPDATE connections SET next_sync=now(),cursor='{"primary":"expired"}' WHERE owner=$1 AND provider='calendar'`, c.owner)
	f.check(err)
	f.check(f.a.schedule(ctx))
	f.work()
	f.proactiveScan()
	items := proactiveRead(c).Suggestions
	if calendar != 2 || len(items) != 1 || !slices.ContainsFunc(initial, func(prior proactiveTestSuggestion) bool {
		return prior.ID == items[0].ID && prior.Source == items[0].Source
	}) {
		t.Fatalf("calendar reset repeated or lost current evidence: %d reads, before %+v, after %+v", calendar, initial, items)
	}
}

func TestObservationRevisionDoesNotReusePriorFeedback(t *testing.T) {
	f := newPersonalFixture(t)
	ctx, c := t.Context(), f.user
	f.deferProviderSync()
	p := defaultProactive()
	p.Enabled, p.ObservationTrial, p.QuietStart, p.QuietEnd = true, true, "", ""
	p.Sources = []string{"calendar"}
	c.call("PUT", "proactive/settings", p, 200, nil)
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	event := source{ID: "primary:revise", Kind: "event", Title: "Deadline: original", At: start,
		Meta: metadata{Calendar: "primary", State: "confirmed", Start: start.Format(time.RFC3339), End: start.Add(time.Hour).Format(time.RFC3339)}}
	f.proactiveIngest("calendar", event)
	f.proactiveScan()
	read := func() []struct {
		ID       string
		Revision string `json:"feedback_revision"`
	} {
		var briefing struct {
			Suggestions []struct {
				ID       string
				Revision string `json:"feedback_revision"`
			}
		}
		c.call("GET", "proactive/briefing", nil, 200, &briefing)
		return briefing.Suggestions
	}
	before := read()
	if len(before) != 1 {
		t.Fatalf("expected one original observation: %+v", before)
	}
	path := "proactive/suggestions/" + before[0].ID
	c.call("POST", path, map[string]string{"decision": "irrelevant", "revision": before[0].Revision}, 200, nil)
	assertRatings := func(want int) {
		t.Helper()
		var n int
		f.check(f.a.db.QueryRow(ctx, "SELECT count(*) FROM ("+observationRatingRows+") ratings", c.owner).Scan(&n))
		if n != want {
			t.Fatalf("ratings=%d, want=%d", n, want)
		}
	}
	assertRatings(1)
	event.Title = "Deadline: revised"
	f.proactiveIngest("calendar", event)
	f.proactiveScan()
	after := read()
	if len(after) != 1 || after[0].ID != before[0].ID || after[0].Revision == "" || after[0].Revision == before[0].Revision {
		t.Fatalf("the old label filtered the revised observation or changed its position key: %+v", after)
	}
	assertRatings(0)
	var history []struct {
		Rating string `json:"trial_feedback"`
		Title  string
	}
	c.call("GET", "proactive/feedback", nil, 200, &history)
	if len(history) != 1 || history[0].Rating != "irrelevant" || history[0].Title != "" {
		t.Fatalf("expected historical feedback without attaching it to the new title: %+v", history)
	}
	c.call("POST", path, map[string]string{"decision": "useful", "revision": before[0].Revision}, 409, nil)
	var refresh struct{ Error string }
	c.call("POST", path, map[string]string{"decision": "useful"}, 409, &refresh)
	if !strings.Contains(refresh.Error, "Reload") {
		t.Fatalf("missing revision did not explain how to recover: %+v", refresh)
	}
	c.call("POST", path, map[string]string{"decision": "useful", "ratingRevision": observationTestRatingRevision(c, before[0].ID)}, 200, nil)
	oldRating := observationTestRatingRevision(c, before[0].ID)
	assertRatings(0) // Editing historical feedback doesn't turn it into a current rating.
	c.call("POST", path, map[string]string{"decision": "useful", "revision": after[0].Revision}, 200, nil)
	assertRatings(1)
	c.call("POST", path, map[string]string{"decision": "irrelevant", "ratingRevision": oldRating}, 409, nil)
	assertRatings(1)
}
