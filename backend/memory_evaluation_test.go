package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type retrievalQuestion struct {
	family, question string
	from, to         *time.Time
	relevant         []string
}

type retrievalCase struct {
	retrievalQuestion
	entity string
}

func memoryEvaluationCorpus(t *testing.T, a *app, c *testClient) ([]retrievalCase, map[string]string, map[string]string) {
	t.Helper()
	ctx := t.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	connections := map[string]string{}
	for _, provider := range []string{"chatgpt", "claude", "gmail", "github", "files", "calendar"} {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO connections(owner,provider) VALUES($1,$2) RETURNING id`, c.owner, provider).Scan(&id); err != nil {
			t.Fatal(err)
		}
		connections[provider] = id
	}
	var queries []retrievalCase
	at := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)
	start, end := at.AddDate(0, 0, 8), at.AddDate(0, 0, 10)
	urls := map[string]string{}
	for projectIndex, project := range []string{"Atlas", "Atlas Edge", "Atlas Ops", "Atlas Studio", "Atlas Cloud"} {
		key := "lab/" + strings.ReplaceAll(strings.ToLower(project), " ", "-")
		docs := []struct{ label, provider, kind, title, body string }{
			{"preference", "claude", "ai_summary", "Report preference", "I prefer a concise weekly benchmark report with one chart."},
			{"original", "chatgpt", "ai_conversation", "Database decision", "We decided to use MySQL for the database."},
			{"migration", "gmail", "mail", "Database migration", "We decided to migrate the database from MySQL to PostgreSQL for snapshot isolation."},
			{"reversal", "files", "local_file", "Database rollback", "We switched the database back to MySQL after the PostgreSQL migration exceeded the downtime limit."},
			{"proposal", "chatgpt", "ai_conversation", "Cache proposal", "The assistant proposed Redis for the shared cache."},
			{"rejection", "claude", "ai_conversation", "Cache rejection", "We rejected Redis for the shared cache because the service must work offline."},
			{"question", "claude", "ai_conversation", "Pending owner", "Open question: Who owns the release notes?"},
			{"commitment", "chatgpt", "ai_conversation", "Profiling commitment", "I will finish the profiler cleanup in issue #42."},
			{"completion", "github", "issue", "Profiler cleanup", "The profiler cleanup in issue #42 shipped and the issue is closed."},
			{"email", "gmail", "mail", "Partner rollout target", "The partner rollout is scheduled for April 3."},
			{"calendar", "calendar", "event", "Partner rollout", "The partner rollout was moved to April 17 after partner confirmation."},
			{"duplicate", "files", "local_file", "Partner rollout notes", "The partner rollout was moved to April 17 after partner confirmation."},
			{"quotation", "chatgpt", "ai_conversation", "Example phrase", "> My nickname is Bluejack.\nThat quotation was an example from a fictional profile."},
		}
		ids := map[string]string{}
		for i, doc := range docs {
			s := source{ID: key + "/" + doc.label, Title: project + " " + doc.title, Body: "Project: " + key + "\n" + doc.body,
				Kind: doc.kind, URL: "https://example.test/" + key + "/" + doc.label, At: at.AddDate(0, 0, i).Add(time.Duration(projectIndex) * time.Hour), Meta: metadata{Repository: key}}
			if doc.kind == "issue" {
				s.Meta.Number, s.Meta.State = "42", "closed"
			}
			connection := connections[doc.provider]
			if err := ingest(ctx, tx, c.owner, connection, doc.provider, "UTC", s); err != nil {
				t.Fatal(err)
			}
			var id, url string
			if err := tx.QueryRow(ctx, `SELECT id,url FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`, c.owner, connection, s.ID).Scan(&id, &url); err != nil {
				t.Fatal(err)
			}
			if err := linkImportProject(ctx, tx, c.owner, id, key, "import"); err != nil {
				t.Fatal(err)
			}
			ids[doc.label], urls[id] = id, url
		}
		var entity string
		if err := tx.QueryRow(ctx, `SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier=$2`, c.owner, key).Scan(&entity); err != nil {
			t.Fatal(err)
		}
		for _, q := range []retrievalQuestion{
			{"preference", "What benchmark report format does the user prefer for " + project + "?", nil, nil, []string{ids["preference"]}},
			{"decision history", "How did the database decision change across sources for " + project + "?", nil, nil, []string{ids["original"], ids["migration"], ids["reversal"]}},
			{"rejected proposal", "Was the Redis cache proposed or rejected for " + project + "?", nil, nil, []string{ids["proposal"], ids["rejection"]}},
			{"open question", "Who owns the release notes for " + project + "?", nil, nil, []string{ids["question"]}},
			{"task completion", "Compare the profiler cleanup commitment with the issue closure for " + project + ".", nil, nil, []string{ids["commitment"], ids["completion"]}},
			{"conflict", "Did the email and calendar disagree about the partner rollout for " + project + "?", nil, nil, []string{ids["email"], ids["calendar"]}},
			{"date filter", "What profiler cleanup shipped for " + project + "?", &start, &end, []string{ids["completion"]}},
			{"corroboration", "Compare partner rollout confirmation across calendar and project notes for " + project + ".", nil, nil, []string{ids["calendar"], ids["duplicate"]}},
			{"quoted claim", "Is Bluejack really the user's nickname for " + project + "?", nil, nil, nil},
			{"absent claim", "What is the emergency pager PIN for " + project + "?", nil, nil, nil},
		} {
			queries = append(queries, retrievalCase{q, entity})
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 50 || len(urls) != 65 {
		t.Fatalf("unexpected corpus size: %d questions, %d sources", len(queries), len(urls))
	}
	return queries, urls, connections
}

func TestMemoryRetrievalEvaluation(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	queries, urls, _ := memoryEvaluationCorpus(t, a, c)
	evaluateMemoryRetrieval(t, a, c, queries, urls, "automatic", false)
	evaluateMemoryRetrieval(t, a, c, queries, urls, "project-filtered", true)
}

func TestMemoryRetrievalAblations(t *testing.T) {
	embeddingModel := os.Getenv("EVAL_OLLAMA_EMBEDDING_MODEL")
	if embeddingModel == "" {
		t.Skip("EVAL_OLLAMA_EMBEDDING_MODEL is unset")
	}
	a := fixtureApp(t)
	a.client.Timeout = 45 * time.Second
	c := register(t, a)
	queries, urls, connections := memoryEvaluationCorpus(t, a, c)
	ctx := t.Context()
	var embedCalls, embedTokens, modelRequests int
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		response, err := http.DefaultTransport.RoundTrip(r)
		modelRequests++
		if err != nil || r.URL.Path != "/api/embed" {
			return response, err
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			return nil, err
		}
		var counts struct {
			PromptEvalCount int `json:"prompt_eval_count"`
		}
		if err := json.Unmarshal(body, &counts); err != nil {
			return nil, err
		}
		embedCalls++
		embedTokens += counts.PromptEvalCount
		response.Body = io.NopCloser(bytes.NewReader(body))
		return response, nil
	})
	for _, connection := range connections {
		if err := a.rebuildEmbeddings(ctx, c.owner, connection, embeddingModel); err != nil {
			t.Fatal(err)
		}
	}
	var model string
	var dimensions, vectors int
	if err := a.db.QueryRow(ctx, `SELECT model,dimensions,count(*) FROM embeddings WHERE owner=$1 GROUP BY model,dimensions`, c.owner).Scan(&model, &dimensions, &vectors); err != nil || vectors != len(urls) {
		t.Fatalf("embedding corpus: model=%s dimensions=%d vectors=%d err=%v", model, dimensions, vectors, err)
	}
	t.Logf("model=%s dimensions=%d vectors=%d index-model-requests=%d index-embedding-calls=%d index-embedding-tokens=%d", model, dimensions, vectors, modelRequests, embedCalls, embedTokens)
	cfg := defaults()
	cfg.EmbeddingModel = embeddingModel
	c.call("PATCH", "settings", cfg, 200, nil)
	for _, variant := range []struct {
		name string
		mode retrievalMode
	}{
		{"lexical", retrievalMode{noVector: true, noResolution: true}},
		{"vector", retrievalMode{noLexical: true, noResolution: true}},
		{"hybrid", retrievalMode{noResolution: true}},
		{"hybrid+resolution", retrievalMode{}},
	} {
		t.Run(variant.name, func(t *testing.T) {
			embedCalls, embedTokens, modelRequests = 0, 0, 0
			c.handler = a.protected(func(w http.ResponseWriter, r *http.Request) { a.searchMemory(w, r, variant.mode) })
			evaluateMemoryRetrieval(t, a, c, queries, urls, variant.name, false)
			t.Logf("model-requests=%d embedding-calls=%d embedding-tokens=%d", modelRequests, embedCalls, embedTokens)
		})
	}
}

type evaluatedSearch struct {
	searchEvidence
	Warning string
	Results []searchResult
	Context searchContext
}

func evaluateMemoryRetrieval(t *testing.T, a *app, c *testClient, queries []retrievalCase, urls map[string]string, mode string, explicit bool) {
	t.Helper()
	sourceProjects := map[string][]string{}
	rows, err := a.db.Query(t.Context(), `SELECT x.source::text, x.entity::text FROM source_entities x JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity) WHERE x.owner=$1 AND e.kind IN ('project','repository') AND `+activeRelationship, c.owner)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var sid, eid string
		if err := rows.Scan(&sid, &eid); err != nil {
			t.Fatal(err)
		}
		sourceProjects[sid] = append(sourceProjects[sid], eid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	type scores struct {
		positive, negative, abstained, labels, topFive, topEight, complete, excerpts int
		valid, citations, citedTotal, citedRelevant, answerCorrect, leakage int
		supported, correctScope, candidates, wrongScope                  int
		reciprocal                                                       float64
		latencies                                                        []time.Duration
	}
	s := scores{}
	for _, q := range queries {
		p := map[string]any{"question": q.question, "from": q.from, "to": q.to}
		if explicit {
			p["entity"] = q.entity
		}
		var out evaluatedSearch
		started := time.Now()
		c.call("POST", "memory/search", p, 200, &out)
		s.latencies = append(s.latencies, time.Since(started))
		if out.Warning != "" {
			t.Fatal(out.Warning)
		}
		if len(out.Context.Projects) == 1 {
			if out.Context.Projects[0].ID == q.entity {
				s.correctScope++
			} else {
				s.wrongScope++
			}
		}
		if slices.ContainsFunc(out.Context.Projects, func(e searchEntity) bool { return e.ID == q.entity }) {
			s.candidates++
		}
		var found, excerpted int
		var leaked bool
		for _, r := range append(slices.Clone(out.Results), out.Citations...) {
			s.citations++
			if url, ok := urls[r.ID]; ok && url == r.URL {
				s.valid++
			}
		}
		for i, hit := range out.Results {
			if !slices.Contains(q.relevant, hit.ID) {
				continue
			}
			if found == 0 {
				s.reciprocal += 1 / float64(i+1)
			}
			found++
			if i < 5 {
				s.topFive++
			}
		}
		for i, cite := range out.Citations {
			s.citedTotal++
			if slices.Contains(q.relevant, cite.ID) {
				s.citedRelevant++
			}
			if q.entity != "" && len(sourceProjects[cite.ID]) > 0 && !slices.Contains(sourceProjects[cite.ID], q.entity) {
				leaked = true
			}
			if slices.Contains(q.relevant, cite.ID) && slices.ContainsFunc(cite.Evidence, func(span evidenceSpan) bool {
				return strings.Contains(out.Answer, fmt.Sprintf("%s [%d]", span.Text, i+1))
			}) {
				excerpted++
			}
		}
		if leaked {
			s.leakage++
		}
		if len(q.relevant) == 0 {
			s.negative++
			if len(out.Citations) == 0 && (out.Status == "no_sources" || out.Status == "unsupported") {
				s.abstained++
				s.answerCorrect++
			}
			continue
		}
		s.positive++
		s.labels += len(q.relevant)
		s.topEight += found
		if found == len(q.relevant) {
			s.complete++
		}
		if excerpted == len(q.relevant) {
			s.excerpts++
		} else if mode == "automatic" {
			t.Logf("automatic incomplete assessed evidence (%s): %d/%d for %q (%s)", q.family, excerpted, len(q.relevant), q.question, out.Status)
		}
		if out.Status == "supported" || out.Status == "conflicting" {
			s.supported++
			if excerpted == len(q.relevant) {
				s.answerCorrect++
			}
		}
	}
	slices.Sort(s.latencies)
	citationPrecision := 0.0
	if s.citedTotal > 0 {
		citationPrecision = float64(s.citedRelevant) / float64(s.citedTotal)
	}
	t.Logf("%s recall@5=%d/%d recall@8=%d/%d MRR@8=%.3f citation-precision=%.3f(%d/%d) answer-correct=%d/%d all-evidence=%d/%d all-evidence-excerpted=%d/%d fully-supported-or-conflicting=%d/%d abstention=%d/%d cross-project-leakage=%d/50 traceable-references=%d/%d top1=%d/50 candidate-recall=%d/50 wrong-single-scope=%d/50 latency-p50=%s latency-p95=%s",
		mode, s.topFive, s.labels, s.topEight, s.labels, s.reciprocal/float64(s.positive), citationPrecision, s.citedRelevant, s.citedTotal, s.answerCorrect, s.positive+s.negative, s.complete, s.positive,
		s.excerpts, s.positive, s.supported, s.positive, s.abstained, s.negative, s.leakage, s.valid, s.citations,
		s.correctScope, s.candidates, s.wrongScope, s.latencies[24], s.latencies[47])
	if s.positive != 40 || s.labels != 70 || s.negative != 10 || s.valid != s.citations || s.citations == 0 {
		t.Fatalf("invalid evaluation counts or source identity: %+v", s)
	}
	if mode == "automatic" && (s.abstained != 10 || s.complete != 40 || s.correctScope != 50 || s.wrongScope != 0 || s.leakage != 0) {
		t.Fatalf("automatic retrieval regressed: %+v", s)
	}
}

func TestMemoryRealisticRetrievalAndAssociationEvaluation(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	ctx := t.Context()

	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	connections := map[string]string{}
	for _, provider := range []string{"github", "files", "gmail", "chatgpt"} {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO connections(owner,provider) VALUES($1,$2) RETURNING id`, c.owner, provider).Scan(&id); err != nil {
			t.Fatal(err)
		}
		connections[provider] = id
	}

	jan := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	mar := time.Date(2025, 3, 18, 14, 0, 0, 0, time.UTC)
	apr := time.Date(2025, 4, 2, 9, 0, 0, 0, time.UTC)
	srcDocs := []struct {
		provider string
		s        source
		repo     string
	}{
		{
			"chatgpt",
			source{
				ID: "phoenix-a-db", Title: "Edge cache architecture",
				Body: "Repository: org-a/phoenix\nWe decided to keep SQLite as the database for the org-a/phoenix edge cache.",
				Kind: "ai_conversation", URL: "https://example.test/org-a/phoenix/1", At: jan,
				Meta: metadata{Repository: "org-a/phoenix"},
			},
			"org-a/phoenix",
		},
		{
			"github",
			source{
				ID: "phoenix-b-db", Title: "Primary database cutover",
				Body: "Repository: org-b/phoenix\nWe decided to migrate the org-b/phoenix database from MySQL to PostgreSQL for tenant isolation.",
				Kind: "issue", URL: "https://example.test/org-b/phoenix/1", At: mar,
				Meta: metadata{Repository: "org-b/phoenix", Number: "19", State: "closed"},
			},
			"org-b/phoenix",
		},
		{
			"chatgpt",
			source{
				ID: "phoenix-override-src", Title: "Queue worker runtime note",
				Body: "Repository: org-a/phoenix\nQueue worker jobs now persist checkpoints in PostgreSQL.",
				Kind: "ai_conversation", URL: "https://example.test/phoenix-override", At: apr,
				Meta: metadata{Repository: "org-a/phoenix", People: []string{"Alice Patel"}},
			},
			"org-a/phoenix",
		},
	}
	sourceIDs := map[string]string{}
	for _, doc := range srcDocs {
		if err := ingest(ctx, tx, c.owner, connections[doc.provider], doc.provider, "UTC", doc.s); err != nil {
			t.Fatal(err)
		}
		var sid string
		if err := tx.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`, c.owner, connections[doc.provider], doc.s.ID).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		if err := linkImportProject(ctx, tx, c.owner, sid, doc.repo, "import"); err != nil {
			t.Fatal(err)
		}
		sourceIDs[doc.s.ID] = sid
	}

	// File ingestion: repository frontmatter associates cleanly; conflicting Project/Repository lines abstain.
	beaconRaw := []byte("---\nrepository: acme/beacon\n---\nThe billing ledger service stores double-entry journal postings in SQLite WAL mode.\n")
	sectionsCount := 0
	beaconSrcs, _, _, err := indexFileSections(ctx, ".md", "markdown", "notes/beacon.md", beaconRaw, apr, "hash-beacon", "cp-beacon", 0, &sectionsCount)
	if err != nil || len(beaconSrcs) != 1 {
		t.Fatalf("beacon indexFileSections: count=%d err=%v", len(beaconSrcs), err)
	}
	beaconSrcs[0].Meta.People = []string{"Alice Patel"}
	if err := ingest(ctx, tx, c.owner, connections["files"], "files", "UTC", beaconSrcs[0]); err != nil {
		t.Fatal(err)
	}
	var beaconFileID string
	if err := tx.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`, c.owner, connections["files"], beaconSrcs[0].ID).Scan(&beaconFileID); err != nil {
		t.Fatal(err)
	}
	if err := ingestFileFacts(ctx, tx, c.owner, beaconFileID, beaconSrcs[0]); err != nil {
		t.Fatal(err)
	}

	conflictRaw := []byte("Project: acme/beacon\nRepository: other/falcon\nMixed reference without a single owner.\n")
	conflictSrcs, _, _, err := indexFileSections(ctx, ".md", "markdown", "notes/conflict.md", conflictRaw, apr, "hash-conflict", "cp-conflict", 0, &sectionsCount)
	if err != nil || len(conflictSrcs) != 1 {
		t.Fatalf("conflict indexFileSections: count=%d err=%v", len(conflictSrcs), err)
	}
	if conflictSrcs[0].Meta.FileProject != "" {
		t.Fatalf("expected conflicting Project/Repository note to abstain, got %q", conflictSrcs[0].Meta.FileProject)
	}
	fmConflictRaw := []byte("---\nrepository: acme/beacon\n---\nProject: other/falcon\nFrontmatter and body conflict.\n")
	fmConflictSrcs, _, _, err := indexFileSections(ctx, ".md", "markdown", "notes/fm-conflict.md", fmConflictRaw, apr, "hash-fm-conflict", "cp-fm-conflict", 0, &sectionsCount)
	if err != nil || len(fmConflictSrcs) != 1 {
		t.Fatalf("frontmatter conflict indexFileSections: count=%d err=%v", len(fmConflictSrcs), err)
	}
	if fmConflictSrcs[0].Meta.FileProject != "" {
		t.Fatalf("expected conflicting frontmatter repository and body Project to abstain, got %q", fmConflictSrcs[0].Meta.FileProject)
	}
	dottedRepoRaw := []byte("---\nrepository: acme/foo.bar\n---\nRepository: acme/foo.bar\nProject: Atlas. Next sentence.\n")
	if got := explicitImportProject("Repository: acme/foo.bar\n"); got != "acme/foo.bar" {
		t.Fatalf("expected dotted repository label to remain intact, got %q", got)
	}
	if got := explicitImportProject("Project: Atlas. Next sentence.\n"); got != "Atlas" {
		t.Fatalf("expected trailing sentence period not to be swallowed, got %q", got)
	}
	dottedConflictSrcs, _, _, err := indexFileSections(ctx, ".md", "markdown", "notes/dotted.md", dottedRepoRaw, apr, "hash-dotted", "cp-dotted", 0, &sectionsCount)
	if err != nil || len(dottedConflictSrcs) != 1 || dottedConflictSrcs[0].Meta.FileProject != "" {
		t.Fatalf("expected dotted repository vs Atlas body conflict to abstain, got %+v err=%v", dottedConflictSrcs, err)
	}
	dottedMatchRaw := []byte("---\nrepository: acme/foo.bar\n---\nRepository: acme/foo.bar\nDotted repository note.\n")
	dottedMatchSrcs, _, _, err := indexFileSections(ctx, ".md", "markdown", "notes/dotted-match.md", dottedMatchRaw, apr, "hash-dotted-match", "cp-dotted-match", 0, &sectionsCount)
	if err != nil || len(dottedMatchSrcs) != 1 || dottedMatchSrcs[0].Meta.FileProject != "acme/foo.bar" {
		t.Fatalf("expected matching dotted repository frontmatter and body to associate with acme/foo.bar, got %+v err=%v", dottedMatchSrcs, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var entityA, entityB, entityBeacon string
	for _, pair := range []struct {
		repo string
		out  *string
	}{
		{"org-a/phoenix", &entityA},
		{"org-b/phoenix", &entityB},
		{"acme/beacon", &entityBeacon},
	} {
		if err := a.db.QueryRow(ctx, `SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier=$2`, c.owner, pair.repo).Scan(pair.out); err != nil {
			t.Fatalf("load entity %s: %v", pair.repo, err)
		}
	}

	// 1. Ambiguous shared slug must abstain rather than leaking across repositories.
	var amb evaluatedSearch
	c.call("POST", "memory/search", map[string]any{"question": "What database decision was made for phoenix?"}, 200, &amb)
	if amb.Status != "ambiguous" || !amb.Context.Ambiguous || amb.Context.Method != "ambiguous" || len(amb.Context.Projects) != 2 || len(amb.Citations) != 0 {
		t.Fatalf("expected ambiguous abstention for shared slug, got status=%s context=%+v results=%d citations=%d", amb.Status, amb.Context, len(amb.Results), len(amb.Citations))
	}

	// 2. Explicit repository identifier disambiguates cleanly with zero cross-project leakage.
	var explicit evaluatedSearch
	c.call("POST", "memory/search", map[string]any{"question": "What database decision was made for org-b/phoenix?"}, 200, &explicit)
	if explicit.Context.Ambiguous || len(explicit.Context.Projects) != 1 || explicit.Context.Projects[0].ID != entityB || len(explicit.Citations) == 0 {
		t.Fatalf("expected explicit repo disambiguation to org-b/phoenix, got status=%s context=%+v citations=%d", explicit.Status, explicit.Context, len(explicit.Citations))
	}
	for _, cite := range explicit.Citations {
		if cite.ID != sourceIDs["phoenix-b-db"] {
			t.Fatalf("cross-project leakage in explicit search: %s", cite.ID)
		}
	}

	// 3. Date window narrows an otherwise ambiguous slug to the active time window repository.
	marFrom := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	marTo := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
	var temporal evaluatedSearch
	c.call("POST", "memory/search", map[string]any{"question": "What database decision was made for phoenix?", "from": marFrom, "to": marTo}, 200, &temporal)
	if temporal.Context.Ambiguous || temporal.Context.Method != "temporal_disambiguation" || len(temporal.Context.Projects) != 1 || temporal.Context.Projects[0].ID != entityB || !strings.Contains(temporal.Answer, "PostgreSQL") {
		t.Fatalf("expected temporal disambiguation to org-b/phoenix, got status=%s context=%+v answer=%q", temporal.Status, temporal.Context, temporal.Answer)
	}

	// 4. Paraphrased question retrieves repository-frontmatter Markdown source.
	var paraphrase evaluatedSearch
	c.call("POST", "memory/search", map[string]any{"question": "Which journal mode does the acme/beacon billing ledger use?"}, 200, &paraphrase)
	if paraphrase.Status != "supported" || len(paraphrase.Results) == 0 || paraphrase.Results[0].ID != beaconFileID {
		t.Fatalf("expected paraphrase retrieval of beacon.md, got status=%s results=%+v", paraphrase.Status, paraphrase.Results)
	}
	if paraphrase.Results[0].Projects != nil || len(paraphrase.Citations) == 0 || paraphrase.Citations[0].Projects != nil {
		t.Fatalf("expected projects to remain omitted without diagnostics=true, got results=%+v citations=%+v", paraphrase.Results[0].Projects, paraphrase.Citations[0].Projects)
	}
	var diagSearch evaluatedSearch
	c.call("POST", "memory/search", map[string]any{"question": "Which journal mode does the acme/beacon billing ledger use?", "diagnostics": true}, 200, &diagSearch)
	if len(diagSearch.Citations) == 0 || diagSearch.Citations[0].Projects == nil || !slices.Equal(*diagSearch.Citations[0].Projects, []string{entityBeacon}) {
		t.Fatalf("expected diagnostics search to expose only project/repository IDs (%s) on citations, got %+v", entityBeacon, diagSearch.Citations)
	}

	// 5. Manual project reassignment persists across subsequent provider re-sync.
	overrideID := sourceIDs["phoenix-override-src"]
	c.call("PATCH", "sources/"+overrideID+"/project", map[string]string{"project": "acme/beacon"}, 200, nil)
	resynced := source{
		ID: "phoenix-override-src", Title: "Queue worker runtime note",
		Body: "Repository: org-a/phoenix\nQueue worker jobs now persist checkpoints in PostgreSQL 17.",
		Kind: "ai_conversation", URL: "https://example.test/phoenix-override", At: apr,
		Meta: metadata{Repository: "org-a/phoenix", People: []string{"Alice Patel"}},
	}
	resyncTx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer resyncTx.Rollback(ctx)
	if err := ingest(ctx, resyncTx, c.owner, connections["chatgpt"], "chatgpt", "UTC", resynced); err != nil {
		t.Fatal(err)
	}
	if err := resyncTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var confirmedCount, excludedCount int
	if err := a.db.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE entity=$3 AND relationship='confirmed'),
		count(*) FILTER (WHERE entity=$4 AND relationship='excluded')
		FROM source_entities WHERE owner=$1 AND source=$2`, c.owner, overrideID, entityBeacon, entityA).Scan(&confirmedCount, &excludedCount); err != nil {
		t.Fatal(err)
	}
	if confirmedCount != 1 || excludedCount != 1 {
		t.Fatalf("expected manual confirmed/excluded overrides to survive re-sync, got confirmed=%d excluded=%d", confirmedCount, excludedCount)
	}
	var afterOverride evaluatedSearch
	c.call("POST", "memory/search", map[string]any{"question": "Where do queue worker checkpoints persist?", "entity": entityA}, 200, &afterOverride)
	if slices.ContainsFunc(afterOverride.Results, func(r searchResult) bool { return r.ID == overrideID }) {
		t.Fatalf("excluded source leaked back into org-a/phoenix search after re-sync")
	}

	// 6. Related entity traversal stays traceable to direct shared sources without inventing unverified roles.
	var related struct {
		Name, Kind string
		Related    []struct{ ID, Source, Name, Kind string }
	}
	c.call("GET", "entities/"+entityBeacon+"/related", nil, 200, &related)
	if len(related.Related) != 1 || related.Related[0].Name != "Alice Patel" || related.Related[0].Kind != "person" ||
		(related.Related[0].Source != beaconFileID && related.Related[0].Source != overrideID) {
		t.Fatalf("expected traceable direct co-occurrence to Alice Patel, got %+v", related)
	}
	var reverseRelated struct {
		Name, Kind string
		Related    []struct{ ID, Source, Name, Kind string }
	}
	c.call("GET", "entities/"+related.Related[0].ID+"/related?entity_kind=repository", nil, 200, &reverseRelated)
	if reverseRelated.Kind != "person" || len(reverseRelated.Related) != 1 ||
		reverseRelated.Related[0].ID != entityBeacon || reverseRelated.Related[0].Source != related.Related[0].Source {
		t.Fatalf("expected symmetric source-backed person->repository relation, got %+v", reverseRelated)
	}
}
