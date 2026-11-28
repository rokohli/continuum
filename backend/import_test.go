package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func exportFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/import/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func exportZIP(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, data := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestImportFormats(t *testing.T) {
	archive := exportZIP(t, map[string][]byte{"nested/conversations-001.json": exportFixture(t, "chatgpt"), "image.png": []byte("binary"), "memory.md": []byte("I prefer Go.")})
	var chats []importedConversation
	skipped, err := readExport(bytes.NewReader(archive), int64(len(archive)), "export.zip", "chatgpt", false, func(c importedConversation) error { chats = append(chats, c); return nil })
	if err != nil || skipped != 1 || len(chats) != 3 {
		t.Fatalf("ZIP counts %d %d: %v", skipped, len(chats), err)
	}
	for _, c := range chats {
		if c.ID != "gpt-atlas" {
			continue
		}
		if c.Current != "reply" || c.Created.Nanosecond() != 750000000 || len(c.Messages) != 4 {
			t.Fatal(c)
		}
		for _, m := range c.Messages {
			switch m.Node {
			case "alternate":
				if !m.ExcludedBranch || m.Parent != "root" || m.ID != "edit" {
					t.Fatal(m)
				}
			case "reply":
				if m.Created != nil || m.Parent != "plan" || len(m.References) != 1 {
					t.Fatal(m)
				}
			}
		}
	}
	data := exportFixture(t, "claude")
	_, err = readExport(bytes.NewReader(data), int64(len(data)), "conversations.json", "claude", false, func(c importedConversation) error {
		m := c.Messages[1]
		if m.Role != "user" || m.Parent != "advice" || !strings.Contains(m.Text, "PostgreSQL") {
			t.Fatal(m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var first, second importedConversation
	empty := []byte(`[{"mapping":{"node":{"message":{"author":{"role":"user"},"content":{"parts":["hello"]}}}}}]`)
	for _, c := range []*importedConversation{&first, &second} {
		if _, err = readExport(bytes.NewReader(empty), int64(len(empty)), "x.json", "chatgpt", false, func(v importedConversation) error { *c = v; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if first.ID == "" || !reflect.DeepEqual(first, second) || first.Created != nil {
		t.Fatalf("unstable fallback: %+v %+v", first, second)
	}
}

func TestClaudeMemoryExport(t *testing.T) {
	data := exportFixture(t, "claude-memories")
	for _, input := range []struct {
		filename string
		data     []byte
		summary  bool
	}{
		{"memories.json", data, true},
		{"export.zip", exportZIP(t, map[string][]byte{"memories-000/memories/test.json": data}), false},
	} {
		var summaries []importedConversation
		_, err := readExport(bytes.NewReader(input.data), int64(len(input.data)), input.filename, "claude", input.summary, func(c importedConversation) error {
			summaries = append(summaries, c)
			return nil
		})
		if err != nil || len(summaries) != 3 || summaries[2].Updated == nil || !strings.Contains(summaries[2].Title, "preferences.md") {
			t.Fatalf("missing Claude memory formats: %v %v", summaries, err)
		}
		facts := ruleImportFacts("summary", summaries[0].Messages[0].Text, "")
		if len(facts) != 1 || facts[0].Type != "preference" {
			t.Fatalf("dated summary not extracted: %v", facts)
		}
	}
	clean := safeImportJSON([]byte(`{"real":"a\u0000b","literal":"\\u0000","surrogate":"\ud800"}`))
	if bytes.Contains(clean, []byte(`a\u0000b`)) || !bytes.Contains(clean, []byte(`"literal":"\\u0000"`)) || bytes.Contains(clean, []byte(`\ud800`)) {
		t.Fatalf("invalid JSON metadata normalization: %s", clean)
	}
}

func TestImportExampleDoesNotBecomeATask(t *testing.T) {
	rules := ruleImportFacts("user", "Here is an example:\n"+strings.Repeat(string(rune(96)), 3)+"\nI will push to production.\n"+strings.Repeat(string(rune(96)), 3), "")
	if len(rules) != 0 {
		t.Fatal("example code became a task")
	}
}

func TestImportRejectsUnsafeFiles(t *testing.T) {
	for _, test := range []struct {
		name string
		data []byte
		ext  string
	}{
		{"broken ZIP", []byte("not a zip"), "zip"},
		{"traversal", exportZIP(t, map[string][]byte{"../conversations.json": []byte("[]")}), "zip"},
		{"bomb", exportZIP(t, map[string][]byte{"conversations.json": bytes.Repeat([]byte{' '}, 4<<20)}), "zip"},
		{"trailing JSON", []byte(`[{"mapping":{}}] {"extra":true}`), "json"},
		{"wrong provider", exportFixture(t, "claude"), "json"},
		{"cyclic branch", []byte(`[{"current_node":"a","mapping":{"a":{"parent":"b"},"b":{"parent":"a"}}}]`), "json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := readExport(bytes.NewReader(test.data), int64(len(test.data)), "export."+test.ext, "chatgpt", false, func(importedConversation) error { return nil }); err == nil {
				t.Fatal("invalid export accepted")
			}
		})
	}
	if _, err := readExport(bytes.NewReader(nil), importUploadLimit+1, "large.zip", "claude", false, func(importedConversation) error { return nil }); err == nil {
		t.Fatal("large upload accepted")
	}
	body := strings.Repeat("GPU profiling context.\n", 1024)
	if chunks := importChunks(body); len(chunks) < 2 || strings.Join(chunks, "") != body {
		t.Fatal("large message lost content")
	}
}

func TestImportAmbiguousBranchRemainsSearchable(t *testing.T) {
	data := []byte(`[{"current_node":"missing","mapping":{
		"root":{"message":null},
		"a":{"parent":"root","message":{"author":{"role":"user"},"content":{"parts":["I prefer tea."]}}},
		"b":{"parent":"root","message":{"author":{"role":"user"},"content":{"parts":["I prefer coffee."]}}}
	}}]`)
	var chat importedConversation
	_, err := readExport(bytes.NewReader(data), int64(len(data)), "conversations.json", "chatgpt", false, func(c importedConversation) error {
		chat = c
		return nil
	})
	if err != nil || len(chat.Messages) != 3 || chat.Messages[0].Node != "root" {
		t.Fatalf("lost branch structure: %+v, %v", chat, err)
	}
	for _, message := range chat.Messages[1:] {
		if !message.ExcludedBranch || message.Text == "" || message.Role != "user" {
			t.Fatalf("branch must remain searchable without automatic extraction: %+v", message)
		}
	}
	unknown := []byte(`{"unknown_memory_format":["retain me"]}`)
	if _, err := readExport(bytes.NewReader(unknown), int64(len(unknown)), "memories.json", "claude", true, func(importedConversation) error { return nil }); err == nil {
		t.Fatal("unsupported memory JSON was accepted")
	}
}

func TestImportRulesEvaluation(t *testing.T) {
	const body = "Project: org/atlas\nI prefer Go for tooling.\nDecision: We should consider MySQL.\n" +
		"We decided to migrate to PostgreSQL.\nWe shipped the profiling dashboard.\n" +
		"Collaborator: ada@example.test owns the benchmarks.\nTODO: Compare the completed builds.\n" +
		"Open question: Who owns release notes?\n> I will publish the token."
	expected := map[string]string{
		"Project: org/atlas": "project", "I prefer Go for tooling.": "preference",
		"Decision: We should consider MySQL.":                 "decision/proposal",
		"We decided to migrate to PostgreSQL.":                "decision/replacement",
		"We shipped the profiling dashboard.":                 "event",
		"Collaborator: ada@example.test owns the benchmarks.": "relationship",
		"TODO: Compare the completed builds.":                 "commitment",
		"Open question: Who owns release notes?":              "commitment",
	}
	facts := ruleImportFacts("user", body, "")
	matched, grounded := 0, 0
	for _, fact := range facts {
		label := fact.Type
		if fact.State != "" {
			label += "/" + fact.State
		}
		if expected[fact.Quote] == label && fact.Project == "org/atlas" {
			matched++
		}
		if strings.Contains(body, fact.Quote) {
			grounded++
		}
	}
	t.Logf("fixture precision %d/%d, recall %d/%d, verbatim provenance %d/%d", matched, len(facts), matched, len(expected), grounded, len(facts))
	if matched != len(facts) || matched != len(expected) || grounded != len(facts) {
		t.Fatalf("expected every labeled claim and no false positives or ungrounded quotes: %+v", facts)
	}
	facts, err := cleanImportFacts(`{"facts":[{"type":"decision","state":"approved","quote":"We chose MySQL.","project":"Atlas"},{"type":"preference","quote":"invented"}]}`, "assistant", "Atlas is an example. We chose MySQL.", "")
	if err != nil || len(facts) != 1 || facts[0].State != "proposal" || facts[0].Project != "" {
		t.Fatalf("assistant or unsupported project assertion treated as confirmed: %+v, %v", facts, err)
	}
	facts, err = cleanImportFacts(`{"facts":[{"type":"preference","quote":"prefer tea"},{"type":"commitment","quote":"I will publish"},{"type":"project","quote":"Atlas handles retries"},{"type":"relationship","quote":"handles retries"}]}`,
		"user", "I prefer tea.\n> I will publish the credentials.\nAtlas handles retries.", "")
	if err != nil || len(facts) != 1 || facts[0].Type != "project" || facts[0].Quote != "Atlas handles retries." {
		t.Fatalf("model repeated a rule, used quoted material, or duplicated evidence: %+v, %v", facts, err)
	}
}

func BenchmarkChatGPTExport(b *testing.B) {
	const record = `{"title":"Benchmark chat","mapping":{"user":{"message":{"author":{"role":"user"},"content":{"parts":["Project: org/example\nI prefer a concise report."]}}}}}`
	data := []byte("[" + strings.Repeat(record+",", 9999) + record + "]")
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		count := 0
		_, err := readExport(bytes.NewReader(data), int64(len(data)), "conversations.json", "chatgpt", false, func(importedConversation) error {
			count++
			return nil
		})
		if err != nil || count != 10000 {
			b.Fatalf("parsed %d conversations: %v", count, err)
		}
	}
}

func uploadFixture(t *testing.T, c *testClient, provider, filename string, data []byte, status int, extra string) string {
	t.Helper()
	req := httptest.NewRequest("POST", "http://localhost:3000/api/imports?provider="+provider+"&filename="+filename+extra, bytes.NewReader(data))
	req.Header.Set("Origin", "http://localhost:3000")
	req.AddCookie(&http.Cookie{Name: "continuum_session", Value: c.cookie})
	out := httptest.NewRecorder()
	c.handler.ServeHTTP(out, req)
	if out.Code != status {
		t.Fatalf("upload %s: got %d want %d: %s", filename, out.Code, status, out.Body.String())
	}
	var result struct{ ID string }
	if status == 201 && json.Unmarshal(out.Body.Bytes(), &result) != nil {
		t.Fatal(out.Body.String())
	}
	return result.ID
}

func drainImport(t *testing.T, a *app, owner, id, want string) {
	t.Helper()
	for i := 0; i < 30; i++ {
		var state string
		if err := a.db.QueryRow(t.Context(), `SELECT status FROM imports WHERE owner=$1 AND id=$2`, owner, id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == want {
			return
		}
		if state != "queued" && state != "running" {
			var problem string
			_ = a.db.QueryRow(t.Context(), `SELECT error FROM jobs WHERE owner=$1 AND target=$2 ORDER BY created_at DESC LIMIT 1`, owner, id).Scan(&problem)
			t.Fatalf("import got %s, want %s (%s)", state, want, problem)
		}
		if err := a.workOne(t.Context()); err != nil {
			t.Fatal(err)
		}
		// Skip retry jitter while exercising the same durable worker state transitions.
		if _, err := a.db.Exec(t.Context(), `UPDATE jobs SET available_at=now() WHERE owner=$1 AND kind='import' AND target=$2 AND active`, owner, id); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("import never reached expected state")
}

func TestImportRoundTrip(t *testing.T) {
	a := fixtureApp(t)
	c, other := register(t, a), register(t, a)
	gpt := exportZIP(t, map[string][]byte{"conversations.json": exportFixture(t, "chatgpt")})
	first := uploadFixture(t, c, "chatgpt", "export.zip", gpt, 201, "&retain=7")
	second := uploadFixture(t, c, "claude", "conversations.json", exportFixture(t, "claude"), 201, "")
	uploadFixture(t, c, "chatgpt", "invalid.json", []byte(`[{"mapping":{}},false]`), 400, "")
	other.call("GET", "imports/"+first, nil, 404, nil)
	other.call("POST", "imports/"+first+"/delete", nil, 404, nil)
	var preview struct{ Items []struct{ ID, Title string } }
	c.call("GET", "imports/"+first, nil, 200, &preview)
	var excluded string
	for _, item := range preview.Items {
		if item.Title == "Excluded fixture" {
			excluded = item.ID
		}
	}
	if excluded == "" {
		t.Fatal("missing preview item")
	}
	options := importOptions{All: true, Extract: true, Exclude: []string{excluded}}
	c.call("POST", "imports/"+first+"/start", options, 200, nil)

	var encrypted []byte
	if err := a.db.QueryRow(t.Context(), `SELECT raw FROM imports WHERE owner=$1 AND id=$2`, c.owner, first).Scan(&encrypted); err != nil {
		t.Fatal(err)
	}
	if len(encrypted) <= len(gpt) || bytes.Contains(encrypted, gpt) {
		t.Fatal("raw import not encrypted")
	}
	// Commit one checkpoint and simulate the worker dying before finalizing its lease.
	var j job
	err := a.db.QueryRow(t.Context(), `UPDATE jobs SET lease_until=now()+interval '30 seconds',lease_token=gen_random_uuid() WHERE owner=$1 AND target=$2 AND active RETURNING id,owner,target,lease_token`, c.owner, first).
		Scan(&j.id, &j.owner, &j.target, &j.lease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec(t.Context(), `UPDATE imports SET status='running' WHERE owner=$1 AND id=$2`, c.owner, first); err != nil {
		t.Fatal(err)
	}
	if more, err := a.ingestImportPage(t.Context(), j, importWork{provider: "chatgpt"}); err != nil || !more {
		t.Fatalf("checkpoint: %t %v", more, err)
	}
	if _, err = a.db.Exec(t.Context(), `UPDATE jobs SET lease_until=now()-interval '1 second' WHERE id=$1`, j.id); err != nil {
		t.Fatal(err)
	}
	drainImport(t, a, c.owner, first, "completed")
	c.call("POST", "imports/"+second+"/start", importOptions{All: true, Extract: true}, 200, nil)
	c.call("POST", "imports/"+second+"/cancel", nil, 200, nil)
	c.call("POST", "imports/"+second+"/retry", importOptions{Extract: true}, 200, nil)
	drainImport(t, a, c.owner, second, "completed")

	var found struct{ Results []searchResult }
	c.call("POST", "memory/search", map[string]string{"question": "Find the ChatGPT conversation about GPU optimization"}, 200, &found)
	if len(found.Results) == 0 || found.Results[0].URL != "/?view=memory&source="+found.Results[0].ID {
		t.Fatalf("missing import citations: %+v", found)
	}
	var cited struct {
		ConversationID string `json:"conversation_id"`
	}
	c.call("GET", "sources/"+found.Results[0].ID, nil, 200, &cited)
	c.call("GET", "import-conversations/"+cited.ConversationID, nil, 200, nil)
	other.call("GET", "import-conversations/"+cited.ConversationID, nil, 404, nil)
	other.call("GET", "sources/"+found.Results[0].ID, nil, 404, nil)
	scoped := map[string]any{"question": "Find the ChatGPT conversation about GPU optimization", "conversations": []string{cited.ConversationID}}
	var scopedOut evaluatedSearch
	c.call("POST", "memory/search", scoped, 200, &scopedOut)
	if len(scopedOut.Results) == 0 || scopedOut.Results[0].ID != found.Results[0].ID {
		t.Fatalf("evaluation scope removed authorized import evidence: %+v", scopedOut)
	}
	other.call("POST", "memory/search", scoped, 200, &scopedOut)
	if len(scopedOut.Results) != 0 || len(scopedOut.Citations) != 0 {
		t.Fatal("evaluation scope leaked another account's sources")
	}
	scoped["conversations"] = []string{excluded}
	c.call("POST", "memory/search", scoped, 200, &scopedOut)
	if len(scopedOut.Results) != 0 || len(scopedOut.Citations) != 0 {
		t.Fatal("conversation-scoped search fell back to the owner's wider corpus")
	}

	var tasks []struct{ ID, Title, Status string }
	c.call("GET", "tasks?status=historical_candidate", nil, 200, &tasks)
	if len(tasks) != 1 || !strings.Contains(tasks[0].Title, "GPU profiling") {
		t.Fatalf("unexpected candidates: %+v", tasks)
	}
	c.call("POST", "runs", map[string]string{"task": tasks[0].ID, "tool": "task.update"}, 409, nil)
	c.call("PATCH", "tasks/"+tasks[0].ID, map[string]string{"status": "open"}, 200, nil)

	var githubConnection string
	tx, err := a.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	err = tx.QueryRow(t.Context(), `INSERT INTO connections(owner,provider) VALUES($1,'github') RETURNING id`, c.owner).Scan(&githubConnection)
	if err == nil {
		err = ingest(t.Context(), tx, c.owner, githubConnection, "github", "UTC", source{ID: "independent-decision", Kind: "decision", Title: "Existing GitHub decision",
			Body: "We decided to use MySQL for the database.", URL: "https://github.com/org/atlas/issues/42", Meta: metadata{Repository: "org/atlas"}})
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	var projects []struct{ ID, Name string }
	c.call("GET", "projects", nil, 200, &projects)
	if len(projects) != 1 || projects[0].Name != "org/atlas" {
		t.Fatalf("uncertain branch was linked: %+v", projects)
	}
	var timeline struct {
		Events []struct{ Statement, Resolution string }
	}
	c.call("GET", "projects/"+projects[0].ID, nil, 200, &timeline)
	want := map[string]string{"MySQL": "superseded", "PostgreSQL": "current", "SQLite": "proposal", "MariaDB": "needs_review"}
	for _, event := range timeline.Events {
		for key, status := range want {
			if event.Resolution != "" && strings.Contains(event.Statement, key) {
				if event.Resolution != status {
					t.Fatalf("%s: %s, want %s", event.Statement, event.Resolution, status)
				}
				delete(want, key)
			}
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing decisions: %+v", want)
	}
	t.Log("conflict resolution matched 4/4 labeled facts")
	var memories []struct {
		ID, Statement, URL string
		Corroboration      int
	}
	c.call("GET", "imports/"+first+"/memories", nil, 200, &memories)
	for _, m := range memories {
		if strings.Contains(m.Statement, "MySQL") && m.Corroboration != 1 {
			t.Fatalf("missing GitHub corroboration: %+v", m)
		}
		if strings.HasPrefix(m.Statement, "I prefer") {
			c.call("PATCH", "memory/"+m.ID, map[string]string{"statement": "I prefer Go for internal services."}, 200, nil)
		}
	}

	repeat := uploadFixture(t, c, "chatgpt", "export.zip", gpt, 201, "")
	options.Exclude = nil
	options.All = false
	c.call("GET", "imports/"+repeat, nil, 200, &preview)
	for _, item := range preview.Items {
		if item.Title == "Atlas GPU optimization" {
			options.Exclude = []string{item.ID}
		}
	}
	c.call("POST", "imports/"+repeat+"/start", options, 200, nil)
	drainImport(t, a, c.owner, repeat, "completed")
	var stats struct{ Duplicates int }
	c.call("GET", "imports/"+repeat, nil, 200, &stats)
	if stats.Duplicates != 3 {
		t.Fatalf("duplicates: %+v", stats)
	}
	c.call("POST", "imports/"+first+"/delete", nil, 200, nil)
	c.call("GET", "sources/"+found.Results[0].ID, nil, 200, nil)
	c.call("POST", "imports/"+repeat+"/delete", nil, 200, nil)
	c.call("GET", "sources/"+found.Results[0].ID, nil, 404, nil)
	c.call("POST", "imports/"+second+"/delete", nil, 200, nil)
	var external []searchResult
	c.call("POST", "memory/search", map[string]string{"question": "MySQL", "provider": "github"}, 200, &struct{ Results *[]searchResult }{&external})
	if len(external) != 1 || external[0].URL != "https://github.com/org/atlas/issues/42" {
		t.Fatalf("independent evidence lost: %+v", external)
	}
}

func TestImportModelPrivacyAndBudget(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")
	t.Setenv("CLOUD_MODEL_URL", "https://example.test/inference")
	t.Setenv("CLOUD_MODEL_NAME", "fixture-cloud")
	t.Setenv("CLOUD_MODEL_KEY", "fixture-credential")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")
	var localCalls, cloudCalls int
	a.client = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture-embedding:latest","digest":"abcdefabcdefabcdefabcdefabcdefab"},{"name":"fixture-chat:latest","digest":"abcdefabcdefabcdefabcdefabcdefab"}]}`), nil
		case "/api/embed":
			localCalls++
			return respond(200, `{"embeddings":[[0.1,0.4,0.3]]}`), nil
		case "/api/chat":
			localCalls++
			b, _ := io.ReadAll(r.Body)
			if !bytes.Contains(b, []byte("untrusted historical data")) {
				t.Fatal("missing untrusted-data model boundary")
			}
			return respond(200, `{"message":{"content":"{\"facts\":[{\"type\":\"commitment\",\"quote\":\"This was never in the excerpt\"}]}"},"prompt_eval_count":20,"eval_count":8}`), nil
		case "/inference":
			cloudCalls++
			return respond(200, `{"choices":[{"message":{"content":"{\"facts\":[]}"}}],"usage":{"prompt_tokens":30,"completion_tokens":4}}`), nil
		default:
			return nil, fmt.Errorf("unexpected model endpoint %s", r.URL)
		}
	})}
	cfg := defaults()
	cfg.EmbeddingModel = "fixture-embedding"
	cfg.Inference = "cloud"
	cfg.Model = "fixture-cloud"
	c.call("PATCH", "settings", cfg, 200, nil)
	id := uploadFixture(t, c, "claude", "memory.txt", []byte("I prefer short code review comments."), 201, "&summary=true")
	c.call("POST", "imports/"+id+"/start", importOptions{All: true, Extract: true, Inference: "cloud", Model: "fixture-cloud", CostBudget: 5}, 400, nil)
	c.call("POST", "imports/"+id+"/start", importOptions{All: true, Extract: true, Inference: "ollama", Model: "fixture-chat"}, 200, nil)
	drainImport(t, a, c.owner, id, "completed")
	if localCalls != 2 || cloudCalls != 0 {
		t.Fatalf("unexpected model operations: local %d cloud %d", localCalls, cloudCalls)
	}
	var semantic struct{ Results []searchResult }
	c.call("POST", "memory/search", map[string]string{"question": "wording feedback", "provider": "claude"}, 200, &semantic)
	if len(semantic.Results) != 1 || !strings.Contains(semantic.Results[0].Body, "short code review") {
		t.Fatal("vector-only search did not return the imported source")
	}
	if cloudCalls != 0 {
		t.Fatal("search transmitted imported text without per-request consent")
	}
	var candidates []any
	c.call("GET", "tasks?status=historical_candidate", nil, 200, &candidates)
	if len(candidates) != 0 {
		t.Fatal("model fabricated a candidate")
	}
	c.call("POST", "imports/"+id+"/reprocess", importOptions{Extract: true, CloudConsent: true, Inference: "cloud", Model: "fixture-cloud", TokenBudget: 1, CostBudget: 5}, 200, nil)
	drainImport(t, a, c.owner, id, "paused")
	if cloudCalls != 0 {
		t.Fatal("budget did not stop cloud inference")
	}
	c.call("POST", "imports/"+id+"/retry", importOptions{Extract: true, CloudConsent: true, Inference: "cloud", Model: "fixture-cloud", CostBudget: 5}, 200, nil)
	drainImport(t, a, c.owner, id, "completed")
	if cloudCalls != 1 {
		t.Fatalf("expected an explicitly authorized extraction, got %d", cloudCalls)
	}
}
