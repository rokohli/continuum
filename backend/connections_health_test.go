package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
   ($1,'files','local',NULL,'{}',now()+interval '1 hour',now(),''),
   ($2,'github','foreign@example.test',NULL,'{}',now(),NULL,'') RETURNING owner,id,provider
 ), jobs_ins AS (
 INSERT INTO jobs(owner,kind,target,available_at,lease_until,attempts)
 SELECT owner,'sync',id,CASE provider WHEN 'github' THEN now()+interval '1 minute' ELSE now() END,
 CASE provider WHEN 'gmail' THEN now()+interval '30 seconds' END,
 CASE provider WHEN 'github' THEN 3 WHEN 'gmail' THEN 1 ELSE 0 END
 FROM fixtures WHERE owner=$1 AND provider IN ('gmail','github')
 ) INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash,suppressed)
 SELECT f.owner,f.id,s.remote_id,s.kind,s.title,'body','https://example.test',now(),s.metadata,'hash',s.suppressed
 FROM fixtures f
 JOIN (VALUES
   ('gmail','m1','email','Email 1','{}'::jsonb,false),
   ('gmail','m2','email','Email 2','{}'::jsonb,false),
   ('gmail','m3','email','Suppressed','{}'::jsonb,true),
   ('files','f1:0','file','Doc p1','{"FilePath":"docs/a.md"}'::jsonb,false),
   ('files','f1:1','file','Doc p2','{"FilePath":"docs/a.md"}'::jsonb,false),
   ('files','f2:0','file','Notes','{"FilePath":"docs/b.md"}'::jsonb,false),
   ('files','f3:0','file','Hidden','{"FilePath":"docs/c.md"}'::jsonb,true)
 ) AS s(provider,remote_id,kind,title,metadata,suppressed) ON s.provider=f.provider AND f.owner=$1`, owner.owner, other.owner); err != nil {
		t.Fatal(err)
	}
	type health struct {
		Provider        string
		SyncState       string `json:"sync_state"`
		SyncAttempts    int    `json:"sync_attempts"`
		BackfillPending bool   `json:"backfill_pending"`
		IndexedCount    int    `json:"indexed_count"`
		Initial         bool   `json:"initial_indexing"`
		Reconnect       bool   `json:"needs_reconnect"`
		SyncAt          string `json:"sync_at"`
	}
	var rows []json.RawMessage
	owner.call("GET", "connections", nil, 200, &rows)
	want := map[string]health{
		"calendar": {SyncState: "scheduled", Initial: true, IndexedCount: 0, SyncAttempts: 0, BackfillPending: false},
		"files":    {SyncState: "scheduled", Initial: false, IndexedCount: 2, SyncAttempts: 0, BackfillPending: false},
		"github":   {SyncState: "retrying", Reconnect: true, IndexedCount: 0, SyncAttempts: 3, BackfillPending: false},
		"gmail":    {SyncState: "syncing", Initial: true, IndexedCount: 2, SyncAttempts: 1, BackfillPending: true},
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
		if !ok || got.SyncState != expected.SyncState || got.Initial != expected.Initial || got.Reconnect != expected.Reconnect ||
			got.IndexedCount != expected.IndexedCount || got.SyncAttempts != expected.SyncAttempts || got.BackfillPending != expected.BackfillPending || got.SyncAt == "" {
			t.Fatalf("unexpected sync health for %s: got=%+v want=%+v", got.Provider, got, expected)
		}
		if fields["credential"] != nil || fields["cursor"] != nil {
			t.Fatal("connection health exposed private sync data")
		}
		delete(want, got.Provider)
	}
}

func TestConnectionProvidersPreflight(t *testing.T) {
	a := fixtureApp(t)
	handler := a.routes()
	unauthReq := httptest.NewRequest("GET", "/api/connections/providers", nil)
	unauthRes := httptest.NewRecorder()
	handler.ServeHTTP(unauthRes, unauthReq)
	if unauthRes.Code != 401 {
		t.Fatalf("expected 401 for unauthenticated preflight, got %d", unauthRes.Code)
	}

	const (
		ghID     = "gh-secret-client-id-123"
		ghSecret = "gh-super-secret-value-456"
		googID   = "goog-secret-client-id-789"
		googSec  = "goog-super-secret-value-012"
	)
	t.Setenv("GITHUB_CLIENT_ID", ghID)
	t.Setenv("GITHUB_CLIENT_SECRET", ghSecret)
	t.Setenv("GOOGLE_CLIENT_ID", "")
	t.Setenv("GOOGLE_CLIENT_SECRET", "")
	t.Setenv("GMAIL_CLIENT_ID", "")
	t.Setenv("GMAIL_CLIENT_SECRET", "")
	t.Setenv("CALENDAR_CLIENT_ID", "")
	t.Setenv("CALENDAR_CLIENT_SECRET", "")

	owner := register(t, a)
	var raw json.RawMessage
	owner.call("GET", "connections/providers", nil, 200, &raw)
	for _, secret := range []string{ghID, ghSecret, googID, googSec, "CLIENT_ID", "CLIENT_SECRET"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("preflight leaked %q in %s", secret, raw)
		}
	}
	var got map[string]bool
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("preflight must contain strictly booleans: %v (%s)", err, raw)
	}
	if len(got) != 3 || !got["github"] || got["gmail"] || got["calendar"] {
		t.Fatalf("unexpected preflight booleans: %+v", got)
	}

	t.Setenv("GOOGLE_CLIENT_ID", googID)
	t.Setenv("GOOGLE_CLIENT_SECRET", googSec)
	t.Setenv("GITHUB_CLIENT_SECRET", "")
	raw = nil
	owner.call("GET", "connections/providers", nil, 200, &raw)
	for _, secret := range []string{ghID, ghSecret, googID, googSec} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("preflight leaked %q in %s", secret, raw)
		}
	}
	got = nil
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("preflight must contain strictly booleans: %v (%s)", err, raw)
	}
	if len(got) != 3 || got["github"] || !got["gmail"] || !got["calendar"] {
		t.Fatalf("unexpected updated preflight booleans: %+v", got)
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
