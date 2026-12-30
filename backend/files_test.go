package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func BenchmarkUnchangedFileScan(b *testing.B) {
	root := b.TempDir()
	owner := "3cccb214-3ea2-4774-8fa6-8d88c09843fa"
	b.Setenv("CONTINUUM_FILES_OWNER", owner)
	b.Setenv("CONTINUUM_FILES_PATH", root)
	body := []byte(strings.Repeat("Synthetic text for a stable working document.\n", 175))
	for i := range 500 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("note-%04d.txt", i)), body, 0600); err != nil {
			b.Fatal(err)
		}
	}
	connector := filesConnector{}
	conn := connection{Owner: owner}
	first, err := connector.sync(b.Context(), conn, "")
	if err != nil {
		b.Fatal(err)
	}
	conn.Cursor = first.Cursor
	b.SetBytes(int64(len(body) * len(conn.Cursor)))
	b.ReportAllocs()
	for b.Loop() {
		batch, err := connector.sync(b.Context(), conn, "")
		if err != nil || len(batch.Sources) != 0 {
			b.Fatalf("unchanged scan produced writes: %d %v", len(batch.Sources), err)
		}
	}
}

func TestApprovedFileFolders(t *testing.T) {
	a := fixtureApp(t)
	c, other := register(t, a), register(t, a)
	ctx := t.Context()
	root := t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", c.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)
	for name, content := range map[string]string{
		"docs/decision.md":   "Project: org/atlas\n[2023-01-01] - We decided to migrate to PostgreSQL for the database.\nTODO: Follow up on org/atlas#42",
		"code/settings.json": `{"engine":"pendulum"}`,
		"code/main.go":       "package pendulum",
		"docs/empty.txt":     "",
		"private/notes.txt":  "privatecanary",
	} {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("private", filepath.Join(root, "shortcut")); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]string{{"../private"}, {"/private"}, {"docs", "docs/nested"}, {".", "docs"}} {
		c.call("POST", "connections/files/connect", map[string]any{"selected": invalid}, 400, nil)
	}
	t.Run("symlink root is rejected", func(t *testing.T) {
		_, err := (filesConnector{}).sync(ctx, connection{Owner: c.owner, Config: connectionConfig{Selected: []string{"shortcut"}}}, "")
		if err == nil {
			t.Fatal("a selected symlink was used as an approved root")
		}
	})
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var github string
	if err = tx.QueryRow(ctx, `INSERT INTO connections(owner,provider) VALUES($1,'github') RETURNING id`, c.owner).Scan(&github); err == nil {
		err = ingest(ctx, tx, c.owner, github, "github", "UTC", source{ID: "42", Kind: "issue", Title: "PostgreSQL rollout complete",
			Body: "PostgreSQL rollout verified.", URL: "https://github.com/org/atlas/issues/42", Meta: metadata{Repository: "org/atlas", Number: "42", State: "closed"}})
	}
	if err != nil {
		t.Fatal(err)
	}
	for provider, evidence := range map[string]source{
		"gmail":    {ID: "mail-1", Kind: "mail", Title: "Atlas rollout update", Body: "Project: org/atlas\nThe staging rollout was reviewed by the database team."},
		"calendar": {ID: "meet-1", Kind: "event", Title: "Atlas architecture review", Body: "Project: org/atlas\nDiscuss the PostgreSQL database migration."},
	} {
		var conn string
		if err = tx.QueryRow(ctx, `INSERT INTO connections(owner,provider) VALUES($1,$2) RETURNING id`, c.owner, provider).Scan(&conn); err == nil {
			err = ingest(ctx, tx, c.owner, conn, provider, "UTC", evidence)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	id := uploadFixture(t, c, "claude", "memory.txt", []byte("Project: org/atlas\n2022-01-01 - We chose MySQL for the database."), 201, "&summary=true")
	c.call("POST", "imports/"+id+"/start", importOptions{All: true, Extract: true}, 200, nil)
	drainImport(t, a, c.owner, id, "completed")
	setFolders := func(paths ...string) {
		t.Helper()
		c.call("POST", "connections/files/connect", map[string]any{"selected": paths}, 200, nil)
	}
	setFolders("docs", "code")
	var conn string
	if err = a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='files'`, c.owner).Scan(&conn); err != nil {
		t.Fatal(err)
	}
	syncNow := func() {
		t.Helper()
		if _, err := a.db.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'sync',$2) ON CONFLICT DO NOTHING`, c.owner, conn); err != nil {
			t.Fatal(err)
		}
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
		var problem string
		if err := a.db.QueryRow(ctx, `SELECT error FROM connections WHERE id=$1`, conn).Scan(&problem); err != nil || problem != "" {
			t.Fatalf("indexing failed: %s %v", problem, err)
		}
	}
	var files []struct {
		Path, Type, Source string
		ModifiedAt         time.Time `json:"modified_at"`
	}
	syncNow()
	var connections []struct {
		Provider, Error string
		LastSync        *time.Time `json:"last_sync"`
		SyncWarning     string     `json:"sync_warning"`
	}
	c.call("GET", "connections", nil, 200, &connections)
	var foundFileWarning bool
	for _, connection := range connections {
		if connection.Provider == "files" {
			foundFileWarning = connection.LastSync != nil && connection.Error == "" &&
				connection.SyncWarning == "Skipped 1 unreadable, oversized, empty, or textless files."
		}
	}
	if !foundFileWarning {
		t.Fatalf("partial file scan should report a warning with successful sync: %+v", connections)
	}
	c.call("GET", "connections/files/indexed", nil, 200, &files)
	if len(files) != 3 || files[0].Type != "code" || files[1].Type != "json" || files[2].Path != "docs/decision.md" {
		t.Fatalf("indexed files differ from selection: %+v", files)
	}
	other.call("GET", "sources/"+files[2].Source, nil, 404, nil)
	other.call("GET", "connections/files/indexed", nil, 200, &files)
	if len(files) != 0 {
		t.Fatal("another account can list the indexed files")
	}
	var result struct{ Results []searchResult }
	c.call("POST", "memory/search", map[string]string{"question": "Which file decisions disagree with Claude about the PostgreSQL database?"}, 200, &result)
	var foundFiles, foundGitHub, foundImport bool
	for _, citation := range result.Results {
		foundFiles = foundFiles || citation.Kind == "local_file" && strings.Contains(citation.Body, "(current)") && strings.Contains(citation.URL, "source=")
		foundGitHub = foundGitHub || citation.URL == "https://github.com/org/atlas/issues/42"
		foundImport = foundImport || citation.Kind == "ai_summary" && strings.Contains(citation.Body, "(superseded)")
	}
	if !foundFiles || !foundGitHub || !foundImport {
		t.Fatalf("cross-source decision or provenance missing: %+v", result.Results)
	}
	var project string
	if err = a.db.QueryRow(ctx, `SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier='org/atlas'`, c.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	c.call("POST", "memory/search", map[string]string{"question": "What have I worked on over the last six months?", "entity": project}, 200, &result)
	providers := map[string]bool{}
	for _, citation := range result.Results {
		providers[citation.Provider] = true
	}
	if !providers["files"] || !providers["gmail"] || !providers["calendar"] || !providers["github"] || providers["claude"] {
		t.Fatalf("period or project selection produced unexpected sources: %+v", result.Results)
	}
	c.call("GET", "tasks?status=suggested", nil, 200, &files)
	if len(files) != 0 {
		t.Fatal("a closed GitHub issue became a new suggestion")
	}
	c.call("POST", "connections/files/pause", nil, 200, nil)
	if err = os.Remove(filepath.Join(root, "code/main.go")); err != nil {
		t.Fatal(err)
	}
	syncNow()
	c.call("GET", "connections/files/indexed", nil, 200, &files)
	if len(files) != 3 {
		t.Fatalf("paused scan modified its index: %+v", files)
	}
	c.call("POST", "connections/files/connect", nil, 200, nil)
	c.call("POST", "connections/files/reindex", nil, 200, nil)
	syncNow()
	c.call("GET", "connections/files/indexed", nil, 200, &files)
	if len(files) != 2 {
		t.Fatalf("resumed reindex did not reconcile deletion: %+v", files)
	}
	setFolders("docs")
	c.call("GET", "connections/files/indexed", nil, 200, &files)
	if len(files) != 1 || files[0].Path != "docs/decision.md" {
		t.Fatalf("removed folder still indexed: %+v", files)
	}
	c.call("DELETE", "sources/"+files[0].Source, nil, 200, nil)
	setFolders("docs")
	c.call("POST", "connections/files/reindex", nil, 200, nil)
	syncNow()
	c.call("GET", "connections/files/indexed", nil, 200, &files)
	if len(files) != 0 {
		t.Fatal("saving the folder selection and reindexing restored a suppressed file")
	}
	monitor := defaultProactive()
	monitor.Enabled, monitor.Sources = true, []string{"files"}
	c.call("PUT", "proactive/settings", monitor, 200, nil)
	c.call("DELETE", "connections/"+conn, map[string]bool{"deleteData": true}, 200, nil)
	c.call("GET", "proactive/settings", nil, 200, &monitor)
	if monitor.Enabled || len(monitor.Sources) != 0 {
		t.Fatalf("revoking folders retained their monitoring grant: %+v", monitor)
	}
	c.call("POST", "memory/search", map[string]string{"question": "What did I decide about the MySQL database?"}, 200, &result)
	if len(result.Results) == 0 || !strings.Contains(result.Results[0].Body, "(current)") {
		t.Fatalf("deleting the file lost independently supported history: %+v", result.Results)
	}
}

func TestFilesAndDraftApproval(t *testing.T) {
	a := fixtureApp(t)
	c, other := register(t, a), register(t, a)
	ctx := t.Context()
	root := t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", c.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)
	note := filepath.Join(root, "studio.md")
	const first = "Project: Orchard Studio\nDecision: We decided to use green stage lighting.\nTODO: Confirm the lighting budget"
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(note, first)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	write(outside, "Sequestered rhinoceros")
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, ".hidden.txt"), "Concealed diplodocus")
	other.call("POST", "connections/files/connect", nil, 403, nil)
	c.call("POST", "connections/files/connect", nil, 200, nil)
	conn := ""
	if err := a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='files'`, c.owner).Scan(&conn); err != nil {
		t.Fatal(err)
	}
	sync := func() {
		t.Helper()
		c.call("POST", "connections/"+conn+"/sync", nil, 200, nil)
		if _, err := a.db.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'sync',$2) ON CONFLICT DO NOTHING`, c.owner, conn); err != nil {
			t.Fatal(err)
		}
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
		var problem string
		if err := a.db.QueryRow(ctx, `SELECT error FROM connections WHERE owner=$1 AND id=$2`, c.owner, conn).Scan(&problem); err != nil || problem != "" {
			t.Fatalf("sync status %q: %v", problem, err)
		}
	}
	sync()
	sync()
	var events int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM source_events WHERE owner=$1`, c.owner).Scan(&events); err != nil || events != 1 {
		t.Fatalf("unchanged file should not be ingested again: %d %v", events, err)
	}
	search := func(question string) []searchResult {
		t.Helper()
		var result struct{ Citations []searchResult }
		c.call("POST", "memory/search", map[string]any{"question": question, "provider": "files"}, 200, &result)
		return result.Citations
	}
	if results := search("green stage lighting"); len(results) != 1 || results[0].Title != "studio.md" || results[0].URL != "/?view=memory&source="+results[0].ID {
		t.Fatalf("expected file evidence: %+v", results)
	}
	for _, question := range []string{"Sequestered rhinoceros", "Concealed diplodocus"} {
		if results := search(question); len(results) != 0 {
			t.Fatalf("unexpected evidence: %+v", results)
		}
	}
	write(filepath.Join(root, "rehearsal.md"), "Project: Orchard Studio\nThe green stage lighting was confirmed at rehearsal.")
	sync()
	t.Setenv("CLOUD_MODEL_NAME", "consent-test")
	t.Setenv("CLOUD_MODEL_KEY", "synthetic")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "1")
	t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
	cfg := defaults()
	cfg.Inference, cfg.Model = "cloud", "consent-test"
	c.call("PATCH", "settings", cfg, 200, nil)
	var cloudCalls int
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "cloud.example.test" {
			return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
		}
		cloudCalls++
		if cloudCalls == 2 {
			return respond(200, `{"choices":[{"message":{"content":"{\"answer_status\":\"supported\",\"claim_order\":[\"E99_1\"]}"}}]}`), nil
		}
		return respond(200, `{"choices":[{"message":{"content":"{\"answer_status\":\"supported\",\"claim_order\":[\"E1_1\",\"E2_1\"]}"}}]}`), nil
	})
	searchInput := map[string]any{"question": "What do the sources say about green stage lighting?", "provider": "files"}
	review := func() string {
		t.Helper()
		delete(searchInput, "cloudApproval")
		var out struct{ CloudDisclosure *memoryDisclosure }
		c.call("POST", "memory/search", searchInput, 200, &out)
		if out.CloudDisclosure == nil {
			t.Fatal("expected exact cloud review for the retrieved files")
		}
		return out.CloudDisclosure.Token
	}
	searchInput["cloudApproval"] = review()
	if cloudCalls != 0 {
		t.Fatalf("cloud request without approval: %d", cloudCalls)
	}
	c.call("POST", "memory/search", searchInput, 200, nil)
	if cloudCalls != 1 {
		t.Fatalf("expected one approved cloud request, got %d", cloudCalls)
	}
	var fallback struct {
		searchEvidence
		Reason string `json:"fallback_reason"`
	}
	searchInput["cloudApproval"] = review()
	c.call("POST", "memory/search", searchInput, 200, &fallback)
	if cloudCalls != 2 || fallback.Reason != "unknown_evidence_id" || len(fallback.Citations) != 2 ||
		!strings.Contains(fallback.Answer, "confirmed at rehearsal") || strings.Contains(fallback.Answer, "E99") {
		t.Fatalf("unknown evidence ID did not fall back to the assessed excerpts: %+v", fallback)
	}

	var task string
	if err := a.db.QueryRow(ctx, `SELECT id FROM tasks WHERE owner=$1 AND origin='files' AND status='suggested' AND title='TODO: Confirm the lighting budget'`, c.owner).Scan(&task); err != nil {
		t.Fatal(err)
	}
	var local struct{ ID, Hash string }
	c.call("POST", "runs", map[string]any{"task": task, "tool": "task.update", "payload": action{Status: "open", Body: "Confirm lighting budget"}}, 201, &local)
	c.call("POST", "runs/"+local.ID+"/approve", map[string]string{"hash": local.Hash}, 200, nil)
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	var localResult struct{ State string }
	c.call("GET", "runs/"+local.ID, nil, 200, &localResult)
	if localResult.State != "verified" {
		t.Fatalf("local state: %s", localResult.State)
	}

	tokenJSON, _ := json.Marshal(token{Access: "mocked"})
	if _, err := a.db.Exec(ctx, `INSERT INTO connections(owner,provider,credential,scopes,account) VALUES($1,'gmail',$2,$3,'owner@example.test')`,
		c.owner, a.seal(tokenJSON, c.owner+":gmail"), gmailRead+" "+gmailCompose); err != nil {
		t.Fatal(err)
	}
	var draft struct{ ID, Hash string }
	p := action{To: "recipient@example.test", Subject: "Lighting budget", Body: "Please confirm the lighting budget."}
	c.call("POST", "runs", map[string]any{"task": task, "tool": "email.draft", "payload": p}, 201, &draft)
	var writes, lookups int
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/drafts"):
			var payload struct{ Message map[string]string }
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Message["raw"] != gmailWire(p, draft.ID) {
				t.Fatalf("invalid draft request: %+v %v", payload, err)
			}
			writes++
			return nil, fmt.Errorf("simulated lost response after Gmail accepted the draft")
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/drafts"):
			lookups++
			if lookups == 1 {
				return respond(200, "{}"), nil
			}
			if !strings.Contains(r.URL.Query().Get("q"), draft.ID) {
				t.Fatal("draft lookup omitted the run identity")
			}
			return respond(200, `{"drafts":[{"id":"saved-draft"}]}`), nil
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/drafts/saved-draft"):
			return respond(200, fmt.Sprintf(`{"id":"saved-draft","message":{"labelIds":["DRAFT"],"payload":{"mimeType":"text/plain","headers":[{"name":"Message-ID","value":%q},{"name":"To","value":%q},{"name":"Subject","value":%q}],"body":{"data":%q}}}}`,
				mailKey(draft.ID), p.To, p.Subject, base64.RawURLEncoding.EncodeToString([]byte(p.Body)))), nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	if err := a.workOne(ctx); err != nil || writes != 0 {
		t.Fatalf("proposal ran before approval: %d %v", writes, err)
	}
	c.call("POST", "runs/"+draft.ID+"/approve", map[string]string{"hash": draft.Hash}, 200, nil)
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `UPDATE jobs SET available_at=now() WHERE owner=$1 AND target=$2`, c.owner, draft.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	var saved struct {
		State string
		Ref   string `json:"provider_ref"`
	}
	c.call("GET", "runs/"+draft.ID, nil, 200, &saved)
	if writes != 1 || lookups != 2 || saved.State != "verified" || saved.Ref != "saved-draft" {
		t.Fatalf("draft recovery: %d writes, %d lookups, %+v", writes, lookups, saved)
	}

	var stale struct{ ID, Hash string }
	c.call("POST", "runs", map[string]any{"task": task, "tool": "task.update", "payload": action{Status: "completed", Body: "Finish task"}}, 201, &stale)
	write(note, strings.Replace(first, "green", "blue", 1))
	sync()
	c.call("POST", "runs/"+stale.ID+"/approve", map[string]string{"hash": stale.Hash}, 409, nil)
	if results := search("blue stage lighting"); len(results) != 1 || !strings.Contains(results[0].Body, "blue") || strings.Contains(results[0].Body, "green") {
		t.Fatalf("updated file: %+v", results)
	}
	c.call("DELETE", "connections/"+conn, map[string]bool{"deleteData": true}, 200, nil)
	if results := search("blue stage lighting"); len(results) != 0 {
		t.Fatalf("revoked file data remained: %+v", results)
	}
}

func TestHostSyncedLocalFolders(t *testing.T) {
	a := fixtureApp(t)
	user, other := register(t, a), register(t, a)
	notesFolder := "/Users/dev/Notes"
	repoFolder := "/Users/dev/Repo"

	// Reject path traversal and files outside selected folders.
	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders": []string{notesFolder},
		"files": []map[string]any{{
			"path":          "/Users/dev/Secret/keys.txt",
			"contentBase64": base64.StdEncoding.EncodeToString([]byte("secret")),
		}},
	}, 400, nil)

	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders": []string{notesFolder, repoFolder},
		"prune":   true,
		"files": []map[string]any{
			{
				"path":          notesFolder + "/roadmap.md",
				"modifiedNanos": time.Now().UnixNano(),
				"contentBase64": base64.StdEncoding.EncodeToString([]byte("Project: Atlas\nWe decided to use local Mac sync for notes.")),
			},
			{
				"path":          repoFolder + "/main.go",
				"modifiedNanos": time.Now().UnixNano(),
				"contentBase64": base64.StdEncoding.EncodeToString([]byte("package main\n// cobalt marker")),
			},
		},
	}, 200, nil)

	var state struct {
		HostSync bool              `json:"hostSync"`
		Folders  []string          `json:"folders"`
		Cursor   map[string]string `json:"cursor"`
	}
	user.call("GET", "connections/files/host-state", nil, 200, &state)
	if !state.HostSync || len(state.Folders) != 2 || len(state.Cursor) != 2 {
		t.Fatalf("unexpected host state: %+v", state)
	}

	var searchReply assistantReply
	user.call("POST", "memory/search", map[string]any{"question": "local Mac sync for notes"}, 200, &searchReply)
	if len(searchReply.Citations) == 0 || !strings.Contains(searchReply.Citations[0].Body, "local Mac sync") {
		t.Fatalf("host-synced note was not searchable: %+v", searchReply)
	}
	var otherReply assistantReply
	other.call("POST", "memory/search", map[string]any{"question": "local Mac sync for notes"}, 200, &otherReply)
	if len(otherReply.Citations) != 0 {
		t.Fatalf("other account read host-synced files: %+v", otherReply)
	}

	// Pause and resume work without CONTINUUM_FILES_OWNER.
	user.call("POST", "connections/files/pause", nil, 200, nil)
	user.call("POST", "connections/files/connect", nil, 200, nil)

	// Removing repoFolder keeps notesFolder intact and prunes cobalt marker.
	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders":      []string{notesFolder},
		"keepExisting": true,
		"files":        []any{},
	}, 200, nil)
	var indexed []struct{ Path string }
	user.call("GET", "connections/files/indexed", nil, 200, &indexed)
	if len(indexed) != 1 || indexed[0].Path != notesFolder+"/roadmap.md" {
		t.Fatalf("expected only notesFolder after removing repoFolder: %+v", indexed)
	}
}

func TestFileSyncRenameDeleteAndSectionShrink(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	ctx := t.Context()
	root := t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", user.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	longBody := "# Long Guide\n" + strings.Repeat("Detailed section line for shrinking test.\n", 100) + "trailingcanarytoken\n"
	writeFile("folderA/shrink.md", longBody)
	writeFile("folderA/rename_me.md", "# Rename Me\nUnique renamecanary token before rename.\n")
	writeFile("folderA/stay.md", "# Stay\nKeep this sibling note intact.\n")
	writeFile("folderB/move.md", "# Move Me\nUnique movecanary token across folders.\n")

	user.call("POST", "connections/files/connect", map[string]any{"selected": []string{"folderA", "folderB"}}, 200, nil)
	var connID string
	if err := a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='files'`, user.owner).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	syncNow := func() {
		t.Helper()
		if _, err := a.db.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'sync',$2) ON CONFLICT DO NOTHING`, user.owner, connID); err != nil {
			t.Fatal(err)
		}
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sectionCount := func(rel string) int {
		t.Helper()
		var n int
		if err := a.db.QueryRow(ctx, `SELECT count(*) FROM sources WHERE owner=$1 AND connection=$2 AND NOT suppressed AND metadata->>'FilePath'=$3`,
			user.owner, connID, rel).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	syncNow()
	initialShrinkSections := sectionCount("folderA/shrink.md")
	if initialShrinkSections < 2 {
		t.Fatalf("expected multi-section shrink.md, got %d sections", initialShrinkSections)
	}
	if sectionCount("folderA/rename_me.md") != 1 || sectionCount("folderB/move.md") != 1 {
		t.Fatalf("expected initial rename_me.md and move.md indexed")
	}
	// Original Markdown is never mutated by read-only indexing.
	if got, err := os.ReadFile(filepath.Join(root, "folderA/shrink.md")); err != nil || string(got) != longBody {
		t.Fatalf("indexing modified source Markdown: err=%v len=%d", err, len(got))
	}

	// Rename inside folderA, move across authorized folders, and shrink shrink.md to 1 section.
	if err := os.Rename(filepath.Join(root, "folderA/rename_me.md"), filepath.Join(root, "folderA/renamed.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "folderB/move.md"), filepath.Join(root, "folderA/moved.md")); err != nil {
		t.Fatal(err)
	}
	shrunkBody := "# Short Guide\nNow only one section remains.\n"
	writeFile("folderA/shrink.md", shrunkBody)
	if _, err := a.db.Exec(ctx, `UPDATE connections SET next_sync=now()-interval '1 second' WHERE id=$1`, connID); err != nil {
		t.Fatal(err)
	}
	syncNow()

	if sectionCount("folderA/rename_me.md") != 0 || sectionCount("folderA/renamed.md") != 1 {
		t.Fatalf("rename reconciliation failed: old=%d new=%d", sectionCount("folderA/rename_me.md"), sectionCount("folderA/renamed.md"))
	}
	if sectionCount("folderB/move.md") != 0 || sectionCount("folderA/moved.md") != 1 {
		t.Fatalf("cross-folder move reconciliation failed: old=%d new=%d", sectionCount("folderB/move.md"), sectionCount("folderA/moved.md"))
	}
	if sectionCount("folderA/shrink.md") != 1 {
		t.Fatalf("trailing sections were not pruned after shrink: got %d want 1", sectionCount("folderA/shrink.md"))
	}
	if sectionCount("folderA/stay.md") != 1 {
		t.Fatalf("sibling file disappeared during reconciliation")
	}

	// Verify old trailing content is absent from search.
	var searchReply struct{ Results []searchResult }
	user.call("POST", "memory/search", map[string]any{"question": "trailingcanarytoken"}, 200, &searchReply)
	if len(searchReply.Results) != 0 {
		t.Fatalf("stale shrunk section remained searchable: %+v", searchReply.Results)
	}

	// Removing folderB reconciles only folderB and keeps all folderA rows intact.
	writeFile("folderB/other.md", "# Folder B Only\nShould be pruned when folderB is removed.\n")
	if _, err := a.db.Exec(ctx, `UPDATE connections SET next_sync=now()-interval '1 second' WHERE id=$1`, connID); err != nil {
		t.Fatal(err)
	}
	syncNow()
	if sectionCount("folderB/other.md") != 1 {
		t.Fatalf("expected folderB/other.md indexed before deselection")
	}
	user.call("POST", "connections/files/connect", map[string]any{"selected": []string{"folderA"}}, 200, nil)
	if sectionCount("folderB/other.md") != 0 || sectionCount("folderA/stay.md") != 1 || sectionCount("folderA/renamed.md") != 1 {
		t.Fatalf("deselecting folderB affected folderA or left folderB rows behind")
	}
}

func TestHostSyncFidelityPruneKeepPathsAndEmbedSkip(t *testing.T) {
	a := fixtureApp(t)
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"all-minilm:latest","digest":"sha256:hostsync00000000000000000000000000000000000000000000000000000000","size":46000000,"details":{"embedding_length":384,"family":"bert"}}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		default:
			return nil, fmt.Errorf("unexpected HTTP request: %s %s", r.Method, r.URL.Path)
		}
	})
	user := register(t, a)
	cfg := defaults()
	cfg.Inference = "off"
	cfg.EmbeddingModel = "all-minilm:latest"
	user.call("PATCH", "settings", cfg, 200, nil)

	ctx := t.Context()
	folderA := "/Users/dev/VaultA"
	folderB := "/Users/dev/VaultB"
	mtime := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC).UnixNano()
	longBody := "# Long\n" + strings.Repeat("Host sync paragraph line for chunk shrink test.\n", 120)
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	activeEmbeds := func() int {
		t.Helper()
		var n int
		if err := a.db.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE owner=$1 AND kind='embed' AND active`, user.owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	clearEmbeds := func() {
		t.Helper()
		if _, err := a.db.Exec(ctx, `UPDATE jobs SET active=false WHERE owner=$1 AND kind='embed' AND active`, user.owner); err != nil {
			t.Fatal(err)
		}
	}
	sectionCount := func(p string) int {
		t.Helper()
		var n int
		if err := a.db.QueryRow(ctx, `SELECT count(*) FROM sources WHERE owner=$1 AND NOT suppressed AND metadata->>'FilePath'=$2`, user.owner, p).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// 1. Initial sync writes 4-part v2-<hash>:<mtime>:<size>:<count> cursor and enqueues 1 embed job.
	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders": []string{folderA, folderB},
		"prune":   true,
		"files": []map[string]any{
			{"path": folderA + "/long.md", "modifiedNanos": mtime, "contentBase64": b64(longBody)},
			{"path": folderB + "/note.md", "modifiedNanos": mtime, "contentBase64": b64("# Note B\nSibling vault note.\n")},
		},
	}, 200, nil)
	if activeEmbeds() != 1 {
		t.Fatalf("expected 1 embed job after initial host sync, got %d", activeEmbeds())
	}
	var state struct {
		Cursor map[string]string `json:"cursor"`
	}
	user.call("GET", "connections/files/host-state", nil, 200, &state)
	_, gotMtime, gotSize, hasSize, gotCount := fileCheckpointStats(state.Cursor[folderA+"/long.md"])
	if !hasSize || gotMtime != mtime || gotSize != int64(len(longBody)) || gotCount < 2 {
		t.Fatalf("host-sync did not emit 4-part v2 cursor with size: %q", state.Cursor[folderA+"/long.md"])
	}
	clearEmbeds()

	// 2. Unchanged repeat host-sync enqueues ZERO embed jobs.
	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders":   []string{folderA, folderB},
		"prune":     true,
		"keepPaths": []string{folderA + "/long.md", folderB + "/note.md"},
		"files": []map[string]any{
			{"path": folderA + "/long.md", "modifiedNanos": mtime, "contentBase64": b64(longBody)},
		},
	}, 200, nil)
	if activeEmbeds() != 0 {
		t.Fatalf("unchanged repeat host-sync enqueued spurious embed job: %d", activeEmbeds())
	}

	// 3. Shrinking long.md prunes trailing sections cleanly.
	shortBody := "# Short\nTrimmed down.\n"
	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders":   []string{folderA, folderB},
		"prune":     true,
		"keepPaths": []string{folderA + "/long.md", folderB + "/note.md"},
		"files": []map[string]any{
			{"path": folderA + "/long.md", "modifiedNanos": mtime + 1, "contentBase64": b64(shortBody)},
		},
	}, 200, nil)
	if sectionCount(folderA+"/long.md") != 1 || sectionCount(folderB+"/note.md") != 1 {
		t.Fatalf("expected long.md shrunk to 1 section and note.md intact: long=%d note=%d",
			sectionCount(folderA+"/long.md"), sectionCount(folderB+"/note.md"))
	}
	clearEmbeds()

	// 4. Shrinking folders without keepExisting/prune still removes out-of-folder rows.
	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders": []string{folderA},
		"files":   []any{},
	}, 200, nil)
	if sectionCount(folderB+"/note.md") != 0 || sectionCount(folderA+"/long.md") != 1 {
		t.Fatalf("removing folderB without keepExisting failed to isolate rows: a=%d b=%d",
			sectionCount(folderA+"/long.md"), sectionCount(folderB+"/note.md"))
	}
	clearEmbeds()

	// 5. Explicit empty keepPaths: [] prunes even files omitted from Files list (and even if Files had a non-kept item).
	user.call("POST", "connections/files/host-sync", map[string]any{
		"folders":   []string{folderA},
		"prune":     true,
		"keepPaths": []string{},
		"files": []map[string]any{
			{"path": folderA + "/long.md", "modifiedNanos": mtime + 2, "contentBase64": b64("# Replaced\nRemoved by empty keepPaths.\n")},
		},
	}, 200, nil)
	if sectionCount(folderA+"/long.md") != 0 {
		t.Fatalf("explicit empty keepPaths did not prune files: %d", sectionCount(folderA+"/long.md"))
	}
}

// buildTestPDF generates a valid 3-page PDF where page 2 is blank for page-citation tests.
func buildTestPDF(page1, page3 string) []byte {
	escape := func(s string) string {
		s = strings.ReplaceAll(s, `\`, `\\`)
		s = strings.ReplaceAll(s, `(`, `\(`)
		return strings.ReplaceAll(s, `)`, `\)`)
	}
	stream := func(text string) string {
		if text == "" {
			return "BT /F1 10 Tf 50 750 Td () Tj ET"
		}
		var b strings.Builder
		b.WriteString("BT /F1 10 Tf 50 750 Td 12 TL\n")
		for len(text) > 0 {
			n := min(80, len(text))
			fmt.Fprintf(&b, "(%s) Tj T*\n", escape(text[:n]))
			text = text[n:]
		}
		b.WriteString("ET")
		return b.String()
	}
	s1, s2, s3 := stream(page1), stream(""), stream(page3)
	objects := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 6 0 R >> >> /Contents 7 0 R >>\nendobj\n",
		"4 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 6 0 R >> >> /Contents 8 0 R >>\nendobj\n",
		"5 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 6 0 R >> >> /Contents 9 0 R >>\nendobj\n",
		"6 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
		fmt.Sprintf("7 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(s1), s1),
		fmt.Sprintf("8 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(s2), s2),
		fmt.Sprintf("9 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(s3), s3),
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = buf.Len()
		buf.WriteString(obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for i := 1; i <= len(objects); i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}

func TestPDFPageCitationsAndLargeFileBounds(t *testing.T) {
	t.Run("oversized text and binary files skip cleanly without re-parsing", func(t *testing.T) {
		root := t.TempDir()
		owner := "3cccb214-3ea2-4774-8fa6-8d88c09843fb"
		t.Setenv("CONTINUUM_FILES_OWNER", owner)
		t.Setenv("CONTINUUM_FILES_PATH", root)

		tooMuchText := filepath.Join(root, "huge.txt")
		if err := os.WriteFile(tooMuchText, bytes.Repeat([]byte("A"), (256<<10)+100), 0600); err != nil {
			t.Fatal(err)
		}
		tooBigFile := filepath.Join(root, "massive.txt")
		if err := os.WriteFile(tooBigFile, []byte("small initial"), 0600); err != nil {
			t.Fatal(err)
		}
		first, err := (filesConnector{}).sync(t.Context(), connection{Owner: owner}, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, _, cnt := fileCheckpointStats(first.Cursor["huge.txt"]); cnt != -1 {
			t.Fatalf("expected huge.txt marked skipped (-1), got %q", first.Cursor["huge.txt"])
		}
		if first.Warning == "" {
			t.Fatal("expected deterministic warning when oversized text file is skipped")
		}
		// Unchanged huge.txt stays skipped on fast-stat without emitting sources.
		second, err := (filesConnector{}).sync(t.Context(), connection{Owner: owner, Cursor: first.Cursor}, "")
		if err != nil || len(second.Sources) != 0 || second.Cursor["huge.txt"] != first.Cursor["huge.txt"] {
			t.Fatalf("expected unchanged skipped huge.txt to stay cached: sources=%d err=%v cursor=%q", len(second.Sources), err, second.Cursor["huge.txt"])
		}
		// Growing massive.txt past 8 MiB deletes its previously indexed section cleanly.
		if err := os.WriteFile(tooBigFile, bytes.Repeat([]byte("B"), (8<<20)+1), 0600); err != nil {
			t.Fatal(err)
		}
		third, err := (filesConnector{}).sync(t.Context(), connection{Owner: owner, Cursor: second.Cursor}, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(third.Sources) != 1 || !third.Sources[0].Deleted || third.Sources[0].ID != fileSectionID("massive.txt", 0) {
			t.Fatalf("expected oversized massive.txt to tombstone prior indexed version, got %+v", third.Sources)
		}
		if _, exists := third.Cursor["massive.txt"]; exists {
			t.Fatalf("expected >8MiB massive.txt removed from cursor")
		}
	})

	t.Run("multi-page PDF preserves exact page numbers across chunking and blank pages", func(t *testing.T) {
		if _, err := exec.LookPath("pdftotext"); err != nil {
			t.Skip("pdftotext not installed")
		}
		page1 := "PAGE_ONE_START " + strings.Repeat("alpha beta gamma delta epsilon ", 90) + "PAGE_ONE_END"
		page3 := "PAGE_THREE_UNIQUE_CITATION"
		pdfBytes := buildTestPDF(page1, page3)
		sections := 0
		sources, cursor, skipped, err := indexFileSections(t.Context(), ".pdf", "pdf", "report.pdf", pdfBytes, time.Now().UTC(), "h1", "v2-h1:1:1", 0, &sections)
		if err != nil || skipped {
			t.Fatalf("PDF indexing failed: skipped=%v err=%v", skipped, err)
		}
		if len(sources) < 3 {
			t.Fatalf("expected at least 3 sections (2 for page 1, 1 for page 3), got %d", len(sources))
		}
		if !strings.HasSuffix(cursor, ":3") && !strings.HasSuffix(cursor, fmt.Sprintf(":%d", len(sources))) {
			t.Fatalf("unexpected PDF cursor count: %q", cursor)
		}
		var page1Chunks, page3Chunks int
		var sawPage3Text bool
		for _, src := range sources {
			switch src.Meta.FilePage {
			case 1:
				page1Chunks++
			case 3:
				page3Chunks++
				if strings.Contains(src.Body, "PAGE_THREE_UNIQUE_CITATION") {
					sawPage3Text = true
				}
			default:
				t.Fatalf("unexpected PDF page number %d (blank page 2 should be skipped): %+v", src.Meta.FilePage, src.Meta)
			}
		}
		if page1Chunks < 2 || page3Chunks != 1 || !sawPage3Text {
			t.Fatalf("unexpected PDF page distribution: page1=%d page3=%d sawPage3=%v", page1Chunks, page3Chunks, sawPage3Text)
		}
	})
}
