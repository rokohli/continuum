package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiagnosticsSubsystemsWarningAndErrorDistinction(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	other := register(t, a)

	// Point backup status to a temporary restore-verified receipt for the active schema.
	var schema string
	if err := a.db.QueryRow(t.Context(), `SELECT max(version) FROM schema_migrations`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	backupDir := t.TempDir()
	receiptPath := filepath.Join(backupDir, "latest.json")
	t.Setenv("CONTINUUM_BACKUP_STATUS", receiptPath)
	writeReceipt := func(payload map[string]any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(receiptPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeReceipt(map[string]any{
		"verified_at":      time.Now().UTC().Format(time.RFC3339),
		"schema":           schema,
		"revision":         "testrev",
		"sha256":           strings.Repeat("a", 64),
		"size_bytes":       1024,
		"restore_verified": true,
		"file":             "db.dump",
		"counts":           map[string]int{"users": 2},
	})

	// Configure coding runner registry with a fresh heartbeat for owner.
	spool := t.TempDir()
	regPath := filepath.Join(spool, "registry", "status.json")
	if err := os.MkdirAll(filepath.Dir(regPath), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODING_OWNER_ID", owner.owner)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", regPath)
	writeRegistry := func(updatedAt time.Time) {
		raw, _ := json.Marshal(map[string]any{
			"updatedAt":    updatedAt.UTC().Format(time.RFC3339),
			"repositories": map[string]string{"rokohli/continuum": strings.Repeat("b", 40)},
			"providers":    []map[string]any{{"agent": "codex", "model": "gpt-5", "intents": []string{"fix"}}},
		})
		if err := os.WriteFile(regPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeRegistry(time.Now())

	// Mock reachable local Ollama with both chat and embedding models.
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/tags" {
			return respond(200, `{"models":[{"name":"qwen3:4b"},{"name":"all-minilm:latest"}]}`), nil
		}
		return respond(404, `{}`), nil
	})
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "qwen3:4b", "embeddingModel": "all-minilm"}, 200, nil)

	// Baseline: healthy across all 7 subsystems.
	type diagResp struct {
		Status     string `json:"status"`
		Subsystems []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Status  string `json:"status"`
			Summary string `json:"summary"`
		} `json:"subsystems"`
		Sync struct {
			Connected int `json:"connected"`
		} `json:"sync"`
		Backup diagnosticsBackupReceipt `json:"backup"`
	}
	subMap := func(d diagResp) map[string]string {
		out := map[string]string{}
		for _, s := range d.Subsystems {
			out[s.ID] = s.Status
		}
		return out
	}

	var okDiag diagResp
	owner.call("GET", "diagnostics", nil, 200, &okDiag)
	if okDiag.Status != "ok" {
		t.Fatalf("expected healthy baseline status=ok, got %+v", okDiag)
	}
	gotSubs := subMap(okDiag)
	for _, wantID := range []string{"migrations", "sync", "queues", "runner", "models", "storage", "backup"} {
		if gotSubs[wantID] != "ok" {
			t.Fatalf("expected subsystem %s=ok, got %q (%+v)", wantID, gotSubs[wantID], okDiag.Subsystems)
		}
	}

	// Warning state: stale runner heartbeat, stale backup (>14d), stale sync age, retrying job, missing embedding model.
	writeRegistry(time.Now().Add(-5 * time.Minute))
	writeReceipt(map[string]any{
		"verified_at":      time.Now().UTC().Add(-20 * 24 * time.Hour).Format(time.RFC3339),
		"schema":           schema,
		"revision":         "testrev",
		"sha256":           strings.Repeat("a", 64),
		"size_bytes":       1024,
		"restore_verified": true,
		"file":             "db.dump",
	})
	var connID string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO connections(owner,provider,account,status,last_sync,next_sync,sync_warning)
 VALUES($1,'github','acct','connected',now()-interval '4 hours',now()+interval '20 minutes','Partial branch scan') RETURNING id`, owner.owner).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO jobs(owner,kind,target,active,available_at,attempts,error)
 VALUES($1,'sync',$2,true,now()+interval '1 minute',1,'temporary 503')`, owner.owner, connID); err != nil {
		t.Fatal(err)
	}
	owner.call("PATCH", "settings", map[string]any{"embeddingModel": "missing-embed"}, 200, nil)

	var warnDiag diagResp
	owner.call("GET", "diagnostics", nil, 200, &warnDiag)
	if warnDiag.Status != "warning" {
		t.Fatalf("expected overall status=warning, got %+v", warnDiag)
	}
	warnSubs := subMap(warnDiag)
	for _, id := range []string{"sync", "queues", "runner", "models", "backup"} {
		if warnSubs[id] != "warning" {
			t.Fatalf("expected subsystem %s=warning, got %q (%+v)", id, warnSubs[id], warnDiag.Subsystems)
		}
	}

	// Owner isolation: second user must not see owner's connections, jobs, or runner warning.
	other.call("PATCH", "settings", map[string]any{"inference": "off"}, 200, nil)
	var otherDiag diagResp
	other.call("GET", "diagnostics", nil, 200, &otherDiag)
	if otherDiag.Sync.Connected != 0 || subMap(otherDiag)["queues"] != "ok" || subMap(otherDiag)["runner"] != "ok" {
		t.Fatalf("diagnostics leaked cross-owner state: %+v", otherDiag)
	}

	// Error state: reconnect required, failed job, unreachable Ollama, and failed backup receipt.
	if _, err := a.db.Exec(t.Context(), `UPDATE connections SET error='reconnect required' WHERE owner=$1 AND id=$2`, owner.owner, connID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `UPDATE jobs SET active=false,error='oauth expired' WHERE owner=$1 AND target=$2`, owner.owner, connID); err != nil {
		t.Fatal(err)
	}
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		return respond(503, `{}`), nil
	})
	writeReceipt(map[string]any{
		"verified_at":      time.Now().UTC().Format(time.RFC3339),
		"schema":           schema,
		"sha256":           strings.Repeat("a", 64),
		"restore_verified": false,
		"error":            "pg_restore failed",
	})

	var errDiag diagResp
	owner.call("GET", "diagnostics", nil, 200, &errDiag)
	if errDiag.Status != "error" {
		t.Fatalf("expected overall status=error, got %+v", errDiag)
	}
	errSubs := subMap(errDiag)
	for _, id := range []string{"sync", "queues", "models", "backup"} {
		if errSubs[id] != "error" {
			t.Fatalf("expected subsystem %s=error, got %q (%+v)", id, errSubs[id], errDiag.Subsystems)
		}
	}
}

func TestDiagnosticsAndBundleRedactSecretsAndExcludeContent(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	ctx := t.Context()

	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/tags" {
			return respond(200, `{"models":[{"name":"qwen3:4b"}]}`), nil
		}
		return respond(404, `{}`), nil
	})

	const (
		bearerSecret   = "Bearer tok_very_secret_bearer_value_123456"
		ghpSecret      = "ghp_superSecretGitHubToken9876543210"
		skSecret       = "sk-proj-superSecretOpenAIKey1234567890"
		keyAssignment  = "CONTINUUM_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		querySecret    = "https://oauth2.googleapis.com/token?access_token=ya29secretAccessToken123456"
		privateEmail   = "private.owner@example.test"
		sourceBodyText = "TOP_SECRET_SOURCE_BODY_DO_NOT_EXPORT"
		memoryStmt     = "TOP_SECRET_MEMORY_STATEMENT_DO_NOT_EXPORT"
		runPromptText  = "TOP_SECRET_RUN_PROMPT_DO_NOT_EXPORT"
	)

	var connID, srcID, runID string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,credential,status,error,sync_warning)
 VALUES($1,'github',$2,'encrypted-secret'::bytea,'connected',$3,$4) RETURNING id`,
		owner.owner, privateEmail,
		"failed calling "+querySecret+" with "+bearerSecret+" and "+ghpSecret,
		"check "+keyAssignment+" for "+privateEmail).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'r1','note','Private Note',$3,'/?view=memory',now(),'{}','h1') RETURNING id`,
		owner.owner, connID, sourceBodyText).Scan(&srcID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash)
 VALUES($1,$2,'semantic',$3,'user',1,'test','h2')`, owner.owner, srcID, memoryStmt); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO jobs(owner,kind,target,active,error)
 VALUES($1,'sync',$2,false,$3)`, owner.owner, connID, "auth failed with "+skSecret); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `INSERT INTO runs(owner,connection,tool,payload,payload_hash,state,outcome)
 VALUES($1,$2,'coding.run',jsonb_build_object('prompt',$3::text),$4,'failed',jsonb_build_object('error','runner failed with '||$5::text)) RETURNING id`,
		owner.owner, connID, runPromptText, strings.Repeat("c", 64), bearerSecret).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`,
		owner.owner, "Rotated token "+ghpSecret+" for "+privateEmail); err != nil {
		t.Fatal(err)
	}

	var diagRaw, bundleRaw json.RawMessage
	owner.call("GET", "diagnostics", nil, 200, &diagRaw)
	owner.call("GET", "diagnostics/bundle", nil, 200, &bundleRaw)

	forbidden := []string{
		"tok_very_secret_bearer_value_123456",
		ghpSecret,
		skSecret,
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"ya29secretAccessToken123456",
		privateEmail,
		sourceBodyText,
		memoryStmt,
		runPromptText,
	}
	for _, label := range []struct {
		name string
		raw  string
	}{
		{"diagnostics", string(diagRaw)},
		{"bundle", string(bundleRaw)},
	} {
		for _, needle := range forbidden {
			if strings.Contains(label.raw, needle) {
				t.Fatalf("%s leaked %q: %s", label.name, needle, label.raw)
			}
		}
		if !strings.Contains(label.raw, "[REDACTED") {
			t.Fatalf("%s did not contain expected redaction markers: %s", label.name, label.raw)
		}
	}

	var bundle struct {
		Status     string            `json:"status"`
		Subsystems []subsystemHealth `json:"subsystems"`
		Redactions []string          `json:"redactions"`
		RecentRuns []map[string]any  `json:"recent_runs"`
	}
	if err := json.Unmarshal(bundleRaw, &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle.Status == "" || len(bundle.Subsystems) != 7 || len(bundle.Redactions) == 0 || len(bundle.RecentRuns) != 1 {
		t.Fatalf("unexpected diagnostic bundle structure: %+v", bundle)
	}
}
