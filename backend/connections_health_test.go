package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"testing"
)

func TestConnectionSyncHealth(t *testing.T) {
	a := fixtureApp(t)
	owner, other := register(t, a), register(t, a)
	if _, err := a.db.Exec(t.Context(), `WITH fixtures AS (
 INSERT INTO connections(owner,provider,account,credential,cursor,next_sync,last_sync,error) VALUES
   ($1,'gmail','gmail@example.test','secret'::bytea,'{"backfillPage":"private-page"}',now()+interval '1 hour',now(),''),
   ($1,'calendar','calendar@example.test',NULL,'{}',now()+interval '1 hour',NULL,''),
   ($1,'github','github@example.test',NULL,'{}',now()+interval '1 hour',now(),'reconnect required'),
   ($2,'github','foreign@example.test',NULL,'{}',now(),NULL,'') RETURNING owner,id,provider
 ) INSERT INTO jobs(owner,kind,target,available_at,lease_until,attempts)
 SELECT owner,'sync',id,CASE provider WHEN 'github' THEN now()+interval '1 minute' ELSE now() END,
 CASE provider WHEN 'gmail' THEN now()+interval '30 seconds' END,1
 FROM fixtures WHERE owner=$1 AND provider<>'calendar'`, owner.owner, other.owner); err != nil {
		t.Fatal(err)
	}
	type health struct {
		Provider  string
		SyncState string `json:"sync_state"`
		Initial   bool   `json:"initial_indexing"`
		Reconnect bool   `json:"needs_reconnect"`
		SyncAt    string `json:"sync_at"`
	}
	var rows []json.RawMessage
	owner.call("GET", "connections", nil, 200, &rows)
	want := map[string]health{
		"calendar": {SyncState: "scheduled", Initial: true},
		"github":   {SyncState: "retrying", Reconnect: true},
		"gmail":    {SyncState: "syncing", Initial: true},
	}
	if len(rows) != len(want) {
		t.Fatalf("expected only this owner's connections, got %d", len(rows))
	}
	for _, raw := range rows {
		var got health
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		expected, ok := want[got.Provider]
		if !ok || got.SyncState != expected.SyncState || got.Initial != expected.Initial || got.Reconnect != expected.Reconnect || got.SyncAt == "" {
			t.Fatalf("unexpected sync health: %+v", got)
		}
		if fields["credential"] != nil || fields["cursor"] != nil {
			t.Fatal("connection health exposed private sync data")
		}
		delete(want, got.Provider)
	}
}

func TestOAuthRefreshRejections(t *testing.T) {
	for _, test := range []struct {
		name, endpoint, code string
		status               int
		reconnect            bool
	}{
		{"Google expired refresh", spec("gmail", false).token, "invalid_grant", 400, true},
		{"GitHub revoked refresh", spec("github", false).token, "bad_refresh_token", 200, true},
		{"Google configuration error", spec("gmail", false).token, "invalid_client", 400, false},
		{"GitHub temporary outage", spec("github", false).token, "server_error", 503, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := &app{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				response := respond(test.status, `{"error":"`+test.code+`","error_description":"private provider response"}`)
				response.Request = r
				return response, nil
			})}}
			_, err := app.exchange(t.Context(), oauthSpec{token: test.endpoint}, url.Values{"grant_type": {"refresh_token"}})
			if err == nil || errors.Is(err, errProviderReconnect) != test.reconnect {
				t.Fatalf("unexpected refresh outcome: %v", err)
			}
		})
	}
}
