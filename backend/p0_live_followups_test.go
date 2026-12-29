package main

import (
	"errors"
	"net/http"
	"testing"

	"continuum/internal/home"
)

func TestExplicitCalendarIDsPreserved(t *testing.T) {
	msg := `Create a 30-minute event on calendar classroom104807362314647421435@group.calendar.google.com (not foo@example.com) and confirm classroom104807362314647421435@group.calendar.google.com.`
	got := home.ExplicitCalendarIDs(msg)
	if len(got) != 1 || got[0] != "classroom104807362314647421435@group.calendar.google.com" {
		t.Fatalf("expected single extracted calendar ID, got %+v", got)
	}
	holiday := home.ExplicitCalendarIDs(`Check en.usa#holiday@group.v.calendar.google.com`)
	if len(holiday) != 1 || holiday[0] != "en.usa#holiday@group.v.calendar.google.com" {
		t.Fatalf("expected holiday calendar ID, got %+v", holiday)
	}
}

func TestConnectionOptionsMapsUpstream401To409(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	ctx := t.Context()

	var calID string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calID))

	f.a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "www.googleapis.com" {
			return respond(http.StatusUnauthorized, `{"error":{"code":401,"message":"Invalid Credentials"}}`), nil
		}
		return f.provider(req)
	})

	var errResp struct {
		Error string `json:"error"`
	}
	f.user.call("GET", "connections/"+calID+"/options", nil, http.StatusConflict, &errResp)
	if errResp.Error != "Reconnect this provider" {
		t.Fatalf("expected 'Reconnect this provider', got %+v", errResp)
	}
}

func TestHomeTurnsResolvesReplacedWorkflowChain(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	ctx := t.Context()

	var threadID, wf1, wf2 string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO assistant_threads(owner,title) VALUES($1,'Test thread') RETURNING id`, f.user.owner).Scan(&threadID))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO workflows(owner,goal,version,step_count,plan_hash) VALUES($1,'Create v1',1,1,'h1') RETURNING id`, f.user.owner).Scan(&wf1))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO workflows(owner,goal,version,step_count,plan_hash,replaces) VALUES($1,'Create v2',2,1,'h2',$2) RETURNING id`, f.user.owner, wf1).Scan(&wf2))
	_, err := f.a.db.Exec(ctx, `INSERT INTO home_turns(owner,thread_id,question,reply) VALUES($1,$2,'Create event',jsonb_build_object('answer','Prepared','workflow',$3::text))`, f.user.owner, threadID, wf1)
	f.check(err)

	var turns []struct {
		Reply struct {
			Workflow string `json:"workflow"`
		} `json:"reply"`
	}
	f.user.call("GET", "assistant/turns?thread="+threadID, nil, 200, &turns)
	if len(turns) != 1 || turns[0].Reply.Workflow != wf2 {
		t.Fatalf("expected thread reload to resolve replacement workflow %s, got %+v", wf2, turns)
	}
}

func TestWorkerSyncDoesNotRetryOnUpstream401(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	ctx := t.Context()

	var jobID, calID, lease string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calID))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO jobs(owner,kind,target,attempts,active,lease_token,lease_until) VALUES($1,'sync',$2,1,true,gen_random_uuid(),now()+interval '30 seconds') RETURNING id,lease_token::text`, f.user.owner, calID).Scan(&jobID, &lease))

	f.check(f.a.finishJob(ctx, job{id: jobID, owner: f.user.owner, kind: "sync", target: calID, attempt: 1, lease: lease}, errors.New("provider returned HTTP 401")))

	var active bool
	var lastErr string
	f.check(f.a.db.QueryRow(ctx, `SELECT active,coalesce(error,'') FROM jobs WHERE id=$1`, jobID).Scan(&active, &lastErr))
	if active || lastErr != "provider returned HTTP 401" {
		t.Fatalf("expected sync job to stop retrying on upstream 401, got active=%v error=%q", active, lastErr)
	}
}
