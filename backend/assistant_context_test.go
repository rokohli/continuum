package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAssistantProjectWork(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	ctx := t.Context()
	if _, err := a.db.Exec(ctx, `WITH c AS (INSERT INTO connections(owner,provider) VALUES($1,'github') RETURNING owner,id),
 s AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT owner,id,'repo','repository','Job Application Agent','','https://github.com/sift-example/job-application-agent',now(),'{}','fixture' FROM c RETURNING owner,id),
 e AS (INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'repository','sift-example/job-application-agent','sift-example/job-application-agent') RETURNING owner,id)
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT e.owner,s.id,e.id,'confirmed' FROM e JOIN s USING(owner)`, user.owner); err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"question": "I need to work on sift", "assistant": true}
	var reply assistantReply
	user.call("POST", "memory/search", request, 200, &reply)
	if len(reply.Citations) != 1 || reply.Citations[0].Title != "Job Application Agent" || len(reply.Items) != 0 {
		t.Fatalf("expected linked project context before tasks exist: %+v", reply)
	}
	if !strings.HasPrefix(reply.Answer, "Did you mean sift-example/job-application-agent?") || reply.Context == nil || !reply.Context.Ambiguous {
		t.Fatalf("expected the repository suggestion to be labeled as tentative: %+v", reply)
	}
	if _, err := a.db.Exec(ctx, `UPDATE sources SET body='Alias: Sift' WHERE owner=$1 AND remote_id='repo'`, user.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO tasks(owner,title,project,status) VALUES
 ($1,'Review the matching rules','sift-example/job-application-agent','in_progress'),
 ($1,'Finished issue','sift-example/job-application-agent','completed'),
 ($1,'Unrelated work','Other','open'),
 ($2,'Someone else’s Sift work','sift','open')`, user.owner, other.owner); err != nil {
		t.Fatal(err)
	}
	reply = assistantReply{}
	user.call("POST", "memory/search", request, 200, &reply)
	if !strings.Contains(reply.Answer, "sift-example/job-application-agent") || strings.HasPrefix(reply.Answer, "Did you mean") || len(reply.Items) != 1 ||
		reply.Items[0].Title != "Review the matching rules" || reply.Items[0].Detail != "in progress" || reply.Items[0].Task == "" {
		t.Fatalf("expected only the owner's active project work: %+v", reply)
	}
	reply = assistantReply{}
	other.call("POST", "memory/search", map[string]any{"question": "I need to work on unknown project", "assistant": true}, 200, &reply)
	if !strings.Contains(reply.Answer, "Which task, issue, or repository") || len(reply.Items)+len(reply.Citations) != 0 {
		t.Fatalf("expected a scoped follow-up with no invented work: %+v", reply)
	}
}

func TestAssistantCalendarAgenda(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	const question = "do i have anything on my calendar for this coming week"
	request := map[string]any{"question": question, "assistant": true}
	var reply assistantReply
	user.call("POST", "memory/search", request, 200, &reply)
	if !reply.Connect {
		t.Fatalf("expected connect guidance: %+v", reply)
	}
	ctx := t.Context()
	credential := a.seal([]byte(`{"access_token":"fixture"}`), user.owner+":calendar")
	if _, err := a.db.Exec(ctx, `WITH c AS (
 INSERT INTO connections(owner,provider,credential,config)
 VALUES($1,'calendar',$2,'{"selected":["primary","shared@example.test"],"exclude":["personal"]}') RETURNING owner,id)
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash,suppressed)
 SELECT owner,id,'primary:hidden-series','event','','','',now(),'{}','',true FROM c`, user.owner, credential); err != nil {
		t.Fatal(err)
	}
	var requests []string
	empty, failing := false, false
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Host != "www.googleapis.com" || r.Header.Get("Authorization") != "Bearer fixture" ||
			q.Get("singleEvents") != "true" || q.Get("timeZone") != "America/Los_Angeles" || !strings.Contains(q.Get("fields"), "description") ||
			q.Get("timeMin") != "2026-03-02T00:00:00-08:00" || q.Get("timeMax") != "2026-03-09T00:00:00-07:00" {
			t.Fatalf("unexpected calendar request: %s %s", r.Method, r.URL)
		}
		requests = append(requests, r.URL.Path)
		if strings.Contains(r.URL.Path, "shared@example.test") && failing {
			return respond(503, "{}"), nil
		}
		if empty || strings.Contains(r.URL.Path, "shared@example.test") {
			return respond(200, "{}"), nil
		}
		if q.Get("pageToken") == "" {
			return respond(200, `{"nextPageToken":"second","items":[
 {"id":"recurring_1","recurringEventId":"recurring","summary":"Weekly sync","htmlLink":"https://calendar.google.com/calendar/event?eid=1","start":{"dateTime":"2026-03-06T18:00:00Z"},"end":{"dateTime":"2026-03-06T18:30:00Z"}},
 {"id":"hidden_1","recurringEventId":"hidden-series","summary":"Forgotten event","start":{"date":"2026-03-03"},"end":{"date":"2026-03-04"}},
 {"id":"excluded","summary":"Excluded event","description":"Personal","start":{"date":"2026-03-03"},"end":{"date":"2026-03-04"}},
 {"id":"cancelled","status":"cancelled","summary":"Cancelled event"}
 ]}`), nil
		}
		if q.Get("pageToken") != "second" {
			t.Fatalf("unexpected page token: %s", r.URL)
		}
		return respond(200, `{"items":[
 {"id":"all-day","summary":"Conference","start":{"date":"2026-03-02"},"end":{"date":"2026-03-04"}},
 {"id":"later","summary":"Outside the week","start":{"date":"2026-03-09"},"end":{"date":"2026-03-10"}}
 ]}`), nil
	})

	now := time.Date(2026, 2, 27, 20, 0, 0, 0, time.UTC)
	check := func(owner string) assistantReply {
		t.Helper()
		reply, handled, err := a.assistantContext(ctx, owner, question, "America/Los_Angeles", now)
		if err != nil || !handled {
			t.Fatalf("calendar intent not handled: %+v %t %v", reply, handled, err)
		}
		return reply
	}
	if reply := check(other.owner); !reply.Connect || len(requests) != 0 {
		t.Fatalf("another owner should not read this calendar: %+v", reply)
	}
	reply = check(user.owner)
	if !strings.Contains(reply.Answer, "Mar 2–Mar 8, 2026") || len(reply.Items) != 2 ||
		reply.Items[0].Title != "Conference" || !strings.Contains(reply.Items[0].Detail, "All day") ||
		reply.Items[1].Title != "Weekly sync" || !strings.Contains(reply.Items[1].Detail, "10:00 AM PST") ||
		reply.Items[1].URL == "" || !slices.Equal(requests, []string{
		"/calendar/v3/calendars/primary/events", "/calendar/v3/calendars/primary/events", "/calendar/v3/calendars/shared@example.test/events",
	}) {
		t.Fatalf("incorrect agenda %+v from %v", reply, requests)
	}
	empty = true
	if reply := check(user.owner); !strings.Contains(reply.Answer, "no events") || len(reply.Items) != 0 {
		t.Fatalf("expected verified empty schedule: %+v", reply)
	}
	failing = true
	if reply := check(user.owner); !strings.Contains(reply.Answer, "couldn’t verify") || reply.Warning == "" {
		t.Fatalf("expected incomplete result, got %+v", reply)
	}
}
