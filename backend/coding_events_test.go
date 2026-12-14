package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCodingEventNormalization(t *testing.T) {
	inputs := []struct{ line, phase string }{
		{`{"stage":"sandbox","data":{"prompt":"private prompt","key":"private key"}}`, "Preparing isolated workspace"},
		{`{"stage":"provider_started","phase":"Running Codex","summary":"private prompt","at":"2026-12-13T10:00:00Z"}`, "Running Codex"},
		{`{"stage":"command","phase":"private prompt","at":"private key"}`, "Running coding agent"},
		{`{"stage":"private prompt","data":{"stderr":"private key"}}`, "Running coding agent"},
		{`{"stage":"diff_ready"}`, "Collecting changes and report"},
		{`{"stage":"report_ready"}`, "Report ready"},
	}
	for _, item := range inputs {
		event, err := normalizeCodingEvent(item.line)
		if err != nil || event.Phase != item.phase || event.Summary == "" {
			t.Fatalf("unexpected event: %+v, %v", event, err)
		}
		raw, _ := json.Marshal(event)
		if len(raw) > 300 || strings.Contains(string(raw), "private") {
			t.Fatalf("unsafe event projection: %s", raw)
		}
	}
}

func TestRunListReturnsLatestCodingPhaseForOwner(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	var id string
	err := a.db.QueryRow(t.Context(), `WITH r AS (
 INSERT INTO runs(owner,tool,payload,payload_hash,state,started_at)
 VALUES($1,'coding.run','{}','fixture','executing',now()) RETURNING id,owner
 )
 INSERT INTO run_events(owner,run,stage,data)
 SELECT r.owner,r.id,'provider',jsonb_build_object('phase',event.phase,'summary','summary')
 FROM r CROSS JOIN (VALUES ('Preparing isolated workspace'),('Running Codex')) event(phase)
 RETURNING run`, user.owner).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	var runs []struct {
		ID, Phase string
		Events    json.RawMessage
	}
	user.call("GET", "runs", nil, 200, &runs)
	if len(runs) != 1 || runs[0].ID != id || runs[0].Phase != "Running Codex" || len(runs[0].Events) != 0 {
		t.Fatalf("unexpected coding run list: %+v", runs)
	}
	other.call("GET", "runs", nil, 200, &runs)
	if len(runs) != 0 {
		t.Fatalf("other owner can see the coding phase: %+v", runs)
	}
	_, err = a.db.Exec(t.Context(), `UPDATE runs SET state='observed' WHERE owner=$1 AND id=$2`, user.owner, id)
	if err != nil {
		t.Fatal(err)
	}
	runs = nil
	user.call("GET", "runs", nil, 200, &runs)
	if len(runs) != 1 || runs[0].Phase != "" {
		t.Fatalf("completed run still shows an active phase: %+v", runs)
	}
}
