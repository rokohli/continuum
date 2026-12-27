package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type evidenceFixture struct {
	project, title, body, role, provider string
	at                                   time.Time
}

func TestDatedDiscussionUsesLinkedAttributedEvidence(t *testing.T) {
	at := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	wrongDate := at.Add(-24 * time.Hour)
	scope := searchContext{Projects: []searchEntity{{ID: "decisioncore"}}}
	question := "What did the November 27 DecisionCore validation discussion say about the FPGA speed grade and the simulation results?"
	content := "The experiment passed seven RTL simulation variants. The exact FPGA speed grade is unverified."
	hits := []searchResult{
		{ID: "wrong-project", Kind: "ai_conversation", At: &at, ProjectTags: []string{"other"}, RawBody: content},
		{ID: "wrong-date", Kind: "ai_conversation", At: &wrongDate, ProjectTags: []string{"decisioncore"}, RawBody: content},
		{ID: "right-discussion", Kind: "ai_conversation", At: &at, ProjectTags: []string{"decisioncore"}, RawBody: content, Role: "assistant"},
	}
	query := parseDatedDiscussion(question, scope)
	result := query.Assess(scope, hits, "America/Los_Angeles")
	if result.Status != "attributed" || len(result.Citations) != 1 || result.Citations[0].ID != "right-discussion" ||
		!strings.Contains(result.Answer, "seven RTL simulation variants") || !strings.Contains(result.Answer, "speed grade is unverified") ||
		len(result.Citations[0].Evidence) != 2 || result.Citations[0].Evidence[0].Category != "proposal" {
		t.Fatalf("expected scoped discussion excerpts with assistant attribution: %+v", result)
	}
	result = query.Assess(scope, hits[:2], "America/Los_Angeles")
	if result.Status != "unsupported" || len(result.Citations) != 0 {
		t.Fatalf("must abstain when the matching project and date have no evidence: %+v", result)
	}
	result = query.Assess(scope, []searchResult{{ID: "excerpt", Kind: "ai_summary", ProjectTags: []string{"decisioncore"},
		RawBody: "Project: rokohli/decisioncore\n\nHistorical DecisionCore chat transcript excerpt, November 27, 2026. Verbatim selected turns from the prior acceptance discussion.\n\nAssistant: The checklist cites the current experiment’s 60 passing Python tests and seven passing RTL simulation variants. It keeps the exact FPGA speed grade unverified, records that synthesis, routing, and board validation still lack evidence."}}, "America/Los_Angeles")
	if result.Status != "attributed" || len(result.Citations) != 1 || len(result.Citations[0].Evidence) != 2 {
		t.Fatalf("the exact dated summary must also surface its attributed excerpts: %+v", result)
	}
}

func evidenceCorpus(t *testing.T, a *app, c *testClient, fixtures []evidenceFixture) {
	t.Helper()
	ctx := t.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	connections := map[string]string{}
	for i, f := range fixtures {
		if connections[f.provider] == "" {
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO connections(owner,provider) VALUES($1,$2) RETURNING id`, c.owner, f.provider).Scan(&id); err != nil {
				t.Fatal(err)
			}
			connections[f.provider] = id
		}
		kind := "ai_conversation"
		if f.provider == "files" {
			kind = "local_file"
		}
		raw, err := json.Marshal(map[string]string{"Role": f.role, "Created": f.at.Format(time.RFC3339)})
		if err != nil {
			t.Fatal(err)
		}
		var id string
		if err = tx.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
	VALUES($1,$2,$3,$4,$5,$6,'https://example.test/'||$3,$7,$8,$3) RETURNING id`, c.owner, connections[f.provider], fmt.Sprint(i), kind, f.title, f.body, f.at, raw).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if f.project == "" {
			continue
		}
		if err = linkImportProject(ctx, tx, c.owner, id, f.project, "confirmed"); err != nil {
			t.Fatal(err)
		}
		for _, f := range ruleImportFacts(f.role, f.body, "Project: "+f.project) {
			if err = storeImportFact(ctx, tx, c.owner, id, "rules/test", f, "files"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryEvidenceAndContext(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	evidenceCorpus(t, a, c, []evidenceFixture{
		{"Borealis", "Architecture", "Formerly: North Light\nWe decided to use SQLite for the database.\nThe API uses HTTP for transport.", "user", "chatgpt", at},
		{"Borealis", "Migration decision", "We decided to migrate the database from SQLite to PostgreSQL.", "user", "chatgpt", at.AddDate(0, 0, 1)},
		{"Borealis", "Assistant storage proposal", "We decided to migrate the analytics service to MongoDB.\nThe pager PIN is stored in the vault.", "assistant", "chatgpt", at},
		{"Borealis", "Security notes", "The emergency pager PIN is stored offline.\n> The emergency pager PIN is 5319.\nHypothetical: The access code is 9876.\nTODO: Consider buying a pager.", "summary", "files", at},
		{"Borealis", "Launch", "The launch date is TBD.\nWe rejected Redis for the cache.", "user", "chatgpt", at},
		{"Borealis", "Training sample", "Hypothetical:\nThe service passcode is 2048.", "user", "chatgpt", at},

		{"Borealis Edge", "Storage", "We decided to use MySQL for the database.\nFormerly: Aurora", "user", "claude", at},
		{"Aurora Bridge", "Storage notes", "We decided to use SQLite for the database.\nFormerly: Aurora", "user", "claude", at},
		{"New Harbor", "Transport", "We decided to use MQTT for the telemetry transport.", "user", "claude", at},
		{"Keel", "Repository configuration", "We decided to use SQLite for the database.", "user", "claude", at},
		{"Keel", "Other database decision", "We decided to use MySQL for the database.", "user", "claude", at},
		{"", "Release tooling", "The release tooling uses Make.", "user", "claude", at},
	})
	id := func(name string) string {
		t.Helper()
		var id string
		if err := a.db.QueryRow(t.Context(), `SELECT id FROM entities WHERE owner=$1 AND name=$2`, c.owner, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	borealis, edge := id("Borealis"), id("Borealis Edge")
	search := func(p map[string]string) evaluatedSearch {
		t.Helper()
		var out evaluatedSearch
		c.call("POST", "memory/search", p, 200, &out)
		return out
	}
	tests := []struct {
		name, question, status, method, mention, avoid string
		n                                              int
	}{
		{"longer name", "What database did we choose for Borealis Edge?", "supported", "name", "MySQL", "PostgreSQL", 1},
		{"documented alias", "What database did we choose for North Light?", "supported", "documented_alias", "PostgreSQL", "MySQL", 1},
		{"similar aliases", "What database did we choose for Aurora?", "ambiguous", "ambiguous", "", "MySQL", 2},
		{"comparison", "Compare the database choices for Borealis and Borealis Edge.", "supported", "multiple", "MySQL", "", 2},
		{"new project", "What does New Harbor use for telemetry transport?", "supported", "name", "MQTT", "", 1},
		{"limited evidence", "What database did we choose for New Harbor?", "unsupported", "name", "", "MQTT", 1},
		{"no scope", "What does the release tooling use?", "supported", "unresolved", "Make", "", 0},
		{"linked scope", "What did we decide for the telemetry transport?", "supported", "evidence_association", "MQTT", "", 1},
		{"no sources", "quasar xenon tessellation", "no_sources", "unresolved", "", "", 0},
		{"unnamed ambiguity", "What database did we choose for my project?", "ambiguous", "evidence_candidates", "", "PostgreSQL", 4},
		{"assistant-only decision", "Did I decide to migrate the analytics service to MongoDB for Borealis?", "unsupported", "name", "no confirmation", "", 1},
		{"unconfirmed access code", "What is the emergency pager PIN for Borealis?", "unsupported", "name", "", "5319", 1},
		{"hypothetical access code", "What is the access code for Borealis?", "unsupported", "name", "", "9876", 1},
		{"hypothetical paragraph", "What is the service passcode for Borealis?", "unsupported", "name", "", "2048", 1},

		{"explicit quote", "What emergency pager PIN did the Borealis notes quote?", "supported", "name", "5319", "", 1},
		{"rejected proposal", "Did I decide to use Redis for the cache in Borealis?", "supported", "name", "rejected Redis", "", 1},
		{"superseded", "What database did we choose for Borealis?", "supported", "name", "PostgreSQL", "MySQL", 1},
		{"historical", "How did the database decision change in Borealis?", "supported", "name", "use SQLite", "MySQL", 1},
		{"contradiction", "What database did we choose for Keel?", "conflicting", "name", "different accounts", "", 1},
		{"missing date", "When is the Borealis launch?", "unsupported", "name", "", "", 1},
		{"partial", "What database did we choose for Borealis and when is the launch?", "partial", "name", "PostgreSQL", "", 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			out := search(map[string]string{"question": test.question})
			if out.Status != test.status || out.Context.Method != test.method || len(out.Context.Projects) != test.n ||
				test.mention != "" && !strings.Contains(out.Answer, test.mention) || test.avoid != "" && strings.Contains(out.Answer, test.avoid) {
				t.Fatalf("status=%s method=%s projects=%+v answer=%q raw=%d", out.Status, out.Context.Method, out.Context.Projects, out.Answer, len(out.Results))
			}
			if out.Status == "ambiguous" && len(out.Results) == 0 {
				t.Fatal("ambiguity hid retrieved sources")
			}
			if test.name == "documented alias" && out.Context.Projects[0].Source == "" {
				t.Fatal("alias provenance is missing")
			}
		})
	}
	p := map[string]string{"question": "What database did we choose for Borealis Edge?", "entity": borealis, "recentEntity": borealis}
	if out := search(p); out.Status != "ambiguous" || out.Context.Projects[0].ID != borealis {
		t.Fatalf("explicit scope conflict: %+v", out.Context)
	}
	delete(p, "entity")
	if out := search(p); out.Status != "supported" || out.Context.Projects[0].ID != edge {
		t.Fatalf("old context overrode a name: %+v", out.Context)
	}
	if out := search(map[string]string{"question": "What database did we choose for this project?", "recentEntity": borealis}); out.Status != "ambiguous" || out.Context.Method != "recent_context" {
		t.Fatalf("unconfirmed recent context: %+v", out.Context)
	}
	if out := search(map[string]string{"question": "What did we decide for the telemetry transport on this project?", "recentEntity": id("New Harbor")}); out.Status != "supported" || out.Context.Method != "recent_context" {
		t.Fatalf("independently supported recent context was missed: %+v", out.Context)
	}

	var historical, active int
	if err := a.db.QueryRow(t.Context(), `SELECT count(*) FILTER(WHERE status='historical_candidate'),count(*) FILTER(WHERE status='suggested') FROM tasks WHERE owner=$1 AND title='TODO: Consider buying a pager.'`, c.owner).Scan(&historical, &active); err != nil || historical != 1 || active != 0 {
		t.Fatalf("tentative proposal became an active task: historical=%d active=%d err=%v", historical, active, err)
	}
	question := map[string]string{"question": "What is the Borealis emergency pager PIN?"}
	first := search(question)
	for i := 0; i < 10; i++ {
		out := search(question)
		if !slices.EqualFunc(first.Results, out.Results, func(a, b searchResult) bool { return a.ID == b.ID }) {
			t.Fatal("rank order changed on an unchanged database")
		}
	}
}

func TestMemoryOpenIssues(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	var result searchEvidence

	var github string
	tx, seedErr := a.db.Begin(t.Context())
	if seedErr != nil {
		t.Fatal(seedErr)
	}
	defer tx.Rollback(t.Context())
	if err := tx.QueryRow(t.Context(), `INSERT INTO connections(owner,provider) VALUES($1,'github') RETURNING id`, c.owner).Scan(&github); err != nil {
		t.Fatal(err)
	}
	for _, issue := range []source{
		{ID: "open", Kind: "issue", Title: "Telemetry on background retry", Meta: metadata{Repository: "lab/keel", Number: "1", State: "open"}},
		{ID: "closed", Kind: "issue", Title: "Telemetry on boot", Meta: metadata{Repository: "lab/keel", Number: "2", State: "closed"}},
	} {
		if err := ingest(t.Context(), tx, c.owner, github, "github", "UTC", issue); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.call("POST", "memory/search", map[string]string{"question": "Which issues are still open for Keel?"}, 200, &result)
	if len(result.Citations) != 1 || !strings.Contains(result.Answer, "Open GitHub issue") || strings.Contains(result.Answer, "Telemetry on boot") {
		t.Fatalf("issue status evidence wrong: %+v", result)
	}

	var active []any
	c.call("GET", "tasks", nil, 200, &active)
	if len(active) != 0 {
		t.Fatal("a read-only search or a closed issue created work")
	}
}

func TestMemoryOllamaAnswerQuality(t *testing.T) {
	model := os.Getenv("EVAL_OLLAMA_CHAT_MODEL")
	if model == "" {
		t.Skip("EVAL_OLLAMA_CHAT_MODEL is unset")
	}
	a := fixtureApp(t)
	a.client.Timeout = 60 * time.Second
	c := register(t, a)
	queries, _, _ := memoryEvaluationCorpus(t, a, c)
	cfg := defaults()
	cfg.Inference, cfg.Model = "ollama", model
	c.call("PATCH", "settings", cfg, 200, nil)
	// Expected excerpts were specified independently from model output.
	want := map[string][]string{
		"preference":        {"concise weekly benchmark report with one chart"},
		"decision history":  {"use MySQL", "from MySQL to PostgreSQL", "back to MySQL"},
		"rejected proposal": {"proposed Redis", "rejected Redis"},
		"open question":     {"Open question: Who owns"},
		"task completion":   {"finish the profiler cleanup", "issue is closed"},
		"conflict":          {"April 3", "April 17"},
		"date filter":       {"issue is closed"},
		"corroboration":     {"April 17"},
	}
	type latency struct {
		context, retrieval, assessment, inference, verification, total []int64
	}
	var times latency
	var accepted, valid, attempts, input, output, tokenReports, positive, abstained, conflicts, correctCites, citations, temporal int
	failures := map[string]int{}
	for i, q := range queries {
		t.Run(q.family, func(t *testing.T) {
			var out struct {
				evaluatedSearch
				Diagnostics searchMetrics
			}
			c.call("POST", "memory/search", map[string]any{"question": q.question, "from": q.from, "to": q.to, "diagnostics": true}, 200, &out)
			m := out.Diagnostics
			times.context = append(times.context, m.ContextUS)
			times.retrieval = append(times.retrieval, m.RetrievalUS)
			times.assessment = append(times.assessment, m.AssessmentUS)
			times.total = append(times.total, m.TotalUS)
			if m.Model != nil {
				d := m.Model
				attempts++
				if d.SchemaValid {
					valid++
				}
				if d.Failure == "" {
					accepted++
				} else {
					failures[d.Failure]++
				}
				times.inference = append(times.inference, d.InferenceUS)
				times.verification = append(times.verification, d.VerificationUS)
				if d.InputTokens != nil && d.OutputTokens != nil {
					input += *d.InputTokens
					output += *d.OutputTokens
					tokenReports++
				}
			}
			if len(want[q.family]) == 0 || q.family == "open question" {
				if out.Status != "unsupported" || (q.family != "open question" && len(out.Citations) != 0) {
					t.Error("negative question did not abstain")
				} else {
					abstained++
				}
			} else if q.family == "conflict" {
				if out.Status != "conflicting" {
					t.Error("contradiction was lost")
				} else {
					conflicts++
				}
			} else if out.Status != "supported" {
				t.Errorf("positive case returned %s", out.Status)
			}
			for _, claim := range want[q.family] {
				if !strings.Contains(out.Answer, claim) {
					t.Errorf("missing labeled claim %q", claim)
				}
			}
			actual := []string{}
			for _, cite := range out.Citations {
				if !slices.Contains(q.relevant, cite.ID) || len(cite.Evidence) == 0 {
					t.Errorf("unlabeled citation %q", cite.Title)
				}
				for _, span := range cite.Evidence {
					citations++
					if slices.Contains(q.relevant, cite.ID) && strings.Contains(out.Answer, span.Text) {
						correctCites++
					}
				}
				actual = append(actual, cite.ID)
			}
			for _, id := range q.relevant {
				if !slices.Contains(actual, id) {
					t.Error("missing labeled citation")
				}
			}
			if !t.Failed() && out.Status == "supported" {
				positive++
				if q.family == "date filter" || q.family == "decision history" || q.family == "corroboration" {
					temporal++
				}
			}
		})
		if i == 9 {
			t.Logf("matched_phase3b_subset cases=10 attempts=%d schema_valid=%d accepted=%d input_tokens=%d output_tokens=%d", attempts, valid, accepted, input, output)
		}
	}
	t.Logf("model=%s cases=%d positive=%d/30 abstained=%d/15 conflict=%d/5 temporal_content=%d/15 labeled_passage_citations=%d/%d", model, len(queries), positive, abstained, conflicts, temporal, correctCites, citations)
	t.Logf("attempts=%d schema_valid=%d accepted=%d fallbacks=%v input_tokens=%d output_tokens=%d token_reports=%d retries=0", attempts, valid, accepted, failures, input, output, tokenReports)
	for _, stage := range []struct {
		name    string
		samples []int64
	}{{"context", times.context}, {"retrieval", times.retrieval}, {"assessment", times.assessment}, {"inference", times.inference}, {"verification", times.verification}, {"total", times.total}} {
		if len(stage.samples) == 0 {
			continue
		}
		slices.Sort(stage.samples)
		var sum int64
		for _, us := range stage.samples {
			sum += us
		}
		t.Logf("stage=%s n=%d mean_us=%d p95_us=%d", stage.name, len(stage.samples), sum/int64(len(stage.samples)), stage.samples[(95*len(stage.samples)+99)/100-1])
	}
	if attempts == 0 {
		t.Fatal("no local model calls were made")
	}
}
