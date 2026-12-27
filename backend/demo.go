package main

import (
	"net/http"
	"time"
)

func demoSources(now time.Time) []source {
	at := now.AddDate(0, 0, -1)
	return []source{
		{ID: "architecture", Kind: "decision", Title: "Architecture decision for Studio Relay", Body: "The project architecture review concluded that Studio Relay will use a Go modular monolith and PostgreSQL with pgvector. The team decided to keep background jobs in Postgres, and deferred Redis until measured throughput justifies it.", At: at, Meta: metadata{Repository: "studio/relay", People: []string{"mira@example.test", "devon@example.test"}}},
		{ID: "proposal", Kind: "mail", Title: "Final proposal for Studio Relay", Body: "I'll send the final proposal by Thursday. The budget assumptions are ready for review.", At: at, Meta: metadata{Thread: "proposal", Outbound: true, From: "you@example.test", To: "mira@example.test", People: []string{"mira@example.test"}}},
		{ID: "issue-42", Kind: "issue", Title: "Fix delayed webhook retries", Body: "Retry attempts are delayed after the first provider timeout. The issue is assigned to you.", At: at, Meta: metadata{Repository: "studio/relay", Number: "42", State: "open", Assigned: true}},
		{ID: "pr-27", Kind: "pull", Title: "Review the authentication migration", Body: "The team requested your review of the session migration and token expiry changes.", At: at, Meta: metadata{Repository: "studio/relay", Number: "27", State: "open", Review: true}},
		{ID: "design-reply", Kind: "mail", Title: "Design handoff follow-up", Body: "Could you share the latest design handoff when you have a moment? We can review it next week.", At: at, Meta: metadata{Thread: "handoff", From: "mira@example.test", To: "you@example.test", People: []string{"mira@example.test"}}},
		{ID: "schedule", Kind: "mail", Title: "Plan a Studio Relay discussion", Body: "Could you help schedule a meeting to discuss the release plan? Any afternoon this week works for me.", At: at, Meta: metadata{Thread: "schedule", From: "devon@example.test", To: "you@example.test", People: []string{"devon@example.test"}}},
		{ID: "calendar", Kind: "event", Title: "Release planning", Body: "Review remaining launch dependencies with Mira and Devon.", At: now.AddDate(0, 0, 2), Meta: metadata{Calendar: "primary", Start: now.AddDate(0, 0, 2).Format(time.RFC3339), End: now.AddDate(0, 0, 2).Add(time.Hour).Format(time.RFC3339)}},
		{ID: "closed", Kind: "issue", Title: "Add source citations to the project timeline", Body: "Closed after acceptance review.", At: at, Meta: metadata{Repository: "studio/relay", Number: "19", Assigned: true, State: "closed"}},
	}
}

func (a *app) demo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner := uid(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,scopes,last_sync) VALUES($1,'demo','Synthetic workspace','local fixtures',now())
 ON CONFLICT(owner,provider) DO UPDATE SET last_sync=now(),status='connected' RETURNING id`, owner).Scan(&id)
	if err == nil {
		for _, s := range demoSources(time.Now()) {
			if err = ingest(ctx, tx, owner, id, "demo", "America/Los_Angeles", s); err != nil {
				break
			}
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, "INSERT INTO audit(owner,event) VALUES($1,'Demo workspace enabled')", owner)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, true)
}
