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
	evaluateMemoryRetrieval(t, c, queries, urls, "automatic", false)
	evaluateMemoryRetrieval(t, c, queries, urls, "project-filtered", true)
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
			evaluateMemoryRetrieval(t, c, queries, urls, variant.name, false)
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

func evaluateMemoryRetrieval(t *testing.T, c *testClient, queries []retrievalCase, urls map[string]string, mode string, explicit bool) {
	t.Helper()
	type scores struct {
		positive, negative, abstained, labels, topFive, topEight, complete, excerpts int
		valid, citations, supported, correctScope, candidates, wrongScope            int
		reciprocal                                                                   float64
		latencies                                                                    []time.Duration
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
			if slices.Contains(q.relevant, cite.ID) && slices.ContainsFunc(cite.Evidence, func(span evidenceSpan) bool {
				return strings.Contains(out.Answer, fmt.Sprintf("%s [%d]", span.Text, i+1))
			}) {
				excerpted++
			}
		}
		if len(q.relevant) == 0 {
			s.negative++
			if len(out.Citations) == 0 && (out.Status == "no_sources" || out.Status == "unsupported") {
				s.abstained++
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
		}
	}
	slices.Sort(s.latencies)
	t.Logf("%s recall@5=%d/%d recall@8=%d/%d MRR@8=%.3f all-evidence=%d/%d all-evidence-excerpted=%d/%d fully-supported-or-conflicting=%d/%d abstention=%d/%d traceable-references=%d/%d top1=%d/50 candidate-recall=%d/50 wrong-single-scope=%d/50 latency-p50=%s latency-p95=%s",
		mode, s.topFive, s.labels, s.topEight, s.labels, s.reciprocal/float64(s.positive), s.complete, s.positive,
		s.excerpts, s.positive, s.supported, s.positive, s.abstained, s.negative, s.valid, s.citations,
		s.correctScope, s.candidates, s.wrongScope, s.latencies[24], s.latencies[47])
	if s.positive != 40 || s.labels != 70 || s.negative != 10 || s.valid != s.citations || s.citations == 0 {
		t.Fatalf("invalid evaluation counts or source identity: %+v", s)
	}
	if mode == "automatic" && (s.abstained != 10 || s.complete != 40 || s.correctScope != 50 || s.wrongScope != 0) {
		t.Fatalf("automatic retrieval regressed: %+v", s)
	}
}
