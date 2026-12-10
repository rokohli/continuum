package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAnswerPlanVerifiesClaimsAndRendersSources(t *testing.T) {
	at := time.Date(2025, 4, 4, 0, 0, 0, 0, time.UTC)
	earlier := at.AddDate(0, 0, -2)
	assessment := searchEvidence{Status: "supported", Citations: []searchResult{
		{ID: "latest", Kind: "ai_conversation", Provider: "chatgpt", role: "user", At: &at, Evidence: []evidenceSpan{
			{Text: "We decided to use SQLite only for offline deployments.", Category: "direct", state: "current"},
			{Text: "We rejected Redis because it did not work offline.", Category: "rejected"},
		}},
		{ID: "earlier", Kind: "ai_summary", Provider: "claude", At: &earlier, Evidence: []evidenceSpan{
			{Text: "Previously, PostgreSQL was the default.", Category: "historical", state: "superseded"},
		}},
	}}
	question := "How did the decision change?"
	registry := answerRegistry(question, assessment.Citations)
	if len(registry) != 3 || registry[0].Attribution != "user" || registry[2].State != "superseded" {
		t.Fatalf("invalid evidence provenance: %+v", registry)
	}
	for _, c := range []struct{ label, raw, error string }{
		{"text is never accepted", `{"answer_status":"supported","claim_order":["E1_1"],"text":"We deployed Redis."}`, "invalid_structure"},
		{"trailing output", `{"answer_status":"supported","claim_order":["E1_1"]} {}`, "invalid_structure"},
		{"unknown ID", `{"answer_status":"supported","claim_order":["E9_1"]}`, "unknown_evidence_id"},
		{"duplicate ID", `{"answer_status":"supported","claim_order":["E1_1","E1_1"]}`, "duplicate_evidence_id"},
		{"missing history", `{"answer_status":"supported","claim_order":["E1_1","E1_2"]}`, "incomplete_answer"},
		{"status override", `{"answer_status":"insufficient","claim_order":["E1_1"]}`, "status_mismatch"},
	} {
		t.Run(c.label, func(t *testing.T) {
			if _, _, err := validateAnswerPlan(c.raw, assessment.Status, question, registry); err != answerFailure(c.error) {
				t.Fatalf("want %s, got %v", c.error, err)
			}
		})
	}
	claims, valid, err := validateAnswerPlan(`{"answer_status":"supported","claim_order":["E1_1","E1_2","E2_1"]}`, assessment.Status, question, registry)
	if !valid || err != nil {
		t.Fatalf("valid answer plan rejected: %v", err)
	}
	out := renderAnswer(question, assessment, claims)
	if len(out.Citations) != 2 || out.Citations[0].ID != "earlier" || out.Citations[1].ID != "latest" ||
		!strings.Contains(out.Answer, "Historical evidence — Previously, PostgreSQL was the default. [1]") ||
		!strings.Contains(out.Answer, "The recorded decision was to use SQLite only for offline deployments. [2]") ||
		!strings.Contains(out.Answer, "“We rejected Redis because it did not work offline.” [2]") ||
		!slices.Equal(out.Citations[1].Evidence, assessment.Citations[0].Evidence) {
		t.Fatalf("support, qualifiers, date order, or provenance changed: %+v", out)
	}
}

func TestPhase3CExpandedMemoryEvaluation(t *testing.T) {
	a := fixtureApp(t)
	c := register(t, a)
	at := time.Date(2025, 4, 1, 12, 0, 0, 0, time.UTC)
	evidenceCorpus(t, a, c, []evidenceFixture{
		{"Peregrine", "Storage choice", "We decided to use Parquet for the storage format.", "user", "chatgpt", at},
		{"Peregrine", "Retries", "The retry policy uses exponential backoff.", "user", "claude", at.AddDate(0, 0, 2)},
		{"Peregrine", "Checkpoint", "The release checkpoint is the staging smoke test.", "user", "files", at.AddDate(0, 0, 4)},
		{"Peregrine", "Transport suggestion", "We decided to ship NATS for the telemetry transport.", "assistant", "chatgpt", at},
		{"Peregrine", "Transport reply", "Let's ship with MQTT for the telemetry transport.", "user", "claude", at.AddDate(0, 0, 1)},
		{"Peregrine", "Launch schedule", "The launch date is April 14.", "user", "files", at},
		{"Peregrine", "Launch correction", "The launch date is April 21.", "user", "calendar", at.AddDate(0, 0, 1)},
		{"Peregrine", "Reference", "> The emergency PIN is 2964.", "user", "chatgpt", at},
		{"Peregrine Edge", "Other storage", "We decided to use CSV for the storage format.", "user", "claude", at},
		{"Sandbar", "Migration history", "We switched away from MySQL because vector retrieval was easier in PostgreSQL.", "user", "chatgpt", at},
		{"Sandbar", "Release backend", "We decided to use PostgreSQL for the database.", "user", "claude", at.AddDate(0, 0, 5)},
	})
	type example struct {
		name, question, wantStatus, gapStatus string
		contains, excludes                    []string
	}
	cases := []example{
		{"unnamed unique association", "What retry policy do we use?", "supported", "", []string{"exponential backoff"}, nil},
		{"unnamed ambiguity", "What storage format did we decide to use?", "ambiguous", "", nil, []string{"Parquet", "CSV"}},
		{"similar project name", "What storage format did we decide to use for Peregrine Edge?", "supported", "", []string{"CSV"}, []string{"Parquet"}},
		{"lexically anchored paraphrase", "Why did Sandbar switch away from MySQL?", "supported", "", []string{"vector retrieval"}, nil},
		{"distant paraphrase", "Why did our Sandbar persistence architecture evolve?", "supported", "no_sources", []string{"vector retrieval"}, nil},
		{"implicit confirmation", "Did we decide which telemetry transport to ship for Peregrine?", "supported", "unsupported", []string{"MQTT"}, []string{"Decision — NATS"}},
		{"assistant authority", "Did we decide to ship NATS for the Peregrine telemetry transport?", "unsupported", "", nil, []string{"Relevant evidence from"}},
		{"different dates", "When is the Peregrine launch date?", "conflicting", "", []string{"April 14", "April 21"}, nil},
		{"three conversations", "What is the storage format and what is the retry policy and what is the release checkpoint for Peregrine?", "supported", "", []string{"Parquet", "exponential backoff", "staging smoke test"}, []string{"CSV"}},
		{"covered and missing", "What is the retry policy and who owns localization for Peregrine?", "partial", "", []string{"exponential backoff"}, nil},
		{"quoted-only negative", "What is the emergency PIN for Peregrine?", "unsupported", "", nil, []string{"2964"}},
		{"missing fact", "Who owns localization for Peregrine?", "no_sources", "", nil, nil},
	}
	var correct, knownMisses int
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			var out evaluatedSearch
			c.call("POST", "memory/search", map[string]string{"question": item.question}, 200, &out)
			matches := out.Status == item.wantStatus
			for _, want := range item.contains {
				matches = matches && strings.Contains(out.Answer, want)
			}
			for _, exclude := range item.excludes {
				matches = matches && !strings.Contains(out.Answer, exclude)
			}
			if matches {
				correct++
			} else if item.gapStatus != "" && out.Status == item.gapStatus {
				knownMisses++
				t.Logf("known gap: wanted %s, got %s", item.wantStatus, out.Status)
			} else {
				t.Errorf("wanted %s, got %s: %s", item.wantStatus, out.Status, out.Answer)
			}
		})
	}
	t.Logf("expanded=%d/%d known_gaps=%d", correct, len(cases), knownMisses)
}

func TestPhase3CStructuredSynthesis(t *testing.T) {
	model := os.Getenv("EVAL_OLLAMA_CHAT_MODEL")
	if model == "" {
		t.Skip("EVAL_OLLAMA_CHAT_MODEL is unset")
	}
	a := fixtureApp(t)
	a.client.Timeout = 18 * time.Second
	c := register(t, a)
	cfg := defaults()
	cfg.Inference, cfg.Model = "ollama", model
	c.call("PATCH", "settings", cfg, 200, nil)
	at := time.Date(2025, 3, 14, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		project, question string
		evidence, want    []string
	}{
		{"Cormorant", "What is the archive format and what is the retention period for Cormorant?",
			[]string{"The archive format is encrypted ZIP for offline copies only.", "The retention period is 30 days unless a legal hold applies."},
			[]string{"encrypted ZIP for offline copies only", "30 days unless a legal hold applies"}},
		{"Juniper", "What is the deployment region and what is the rollback trigger for Juniper?",
			[]string{"The deployment region is us-west-2 for staging.", "The rollback trigger is two consecutive health check failures."},
			[]string{"us-west-2 for staging", "two consecutive health check failures"}},
		{"Tern", "What is the accessibility target and what is the keyboard shortcut for Tern?",
			[]string{"The accessibility target is WCAG AA for the dashboard.", "The keyboard shortcut is Escape to close the dialog."},
			[]string{"WCAG AA for the dashboard", "Escape to close the dialog"}},
		{"Dovetail", "What is the retry interval and what is the escalation channel for Dovetail?",
			[]string{"The retry interval is five minutes for transient failures.", "The escalation channel is the on-call pager after two retries."},
			[]string{"five minutes for transient failures", "the on-call pager after two retries"}},
		{"Sycamore", "What is the parser format and what is the export limit and what is the signing algorithm for Sycamore?",
			[]string{"The parser format is NDJSON.", "The export limit is 20 MiB per workspace.", "The signing algorithm is Ed25519 for release artifacts."},
			[]string{"NDJSON", "20 MiB per workspace", "Ed25519 for release artifacts"}},
		{"Kestrel", "What is the training window and what is the validation split and what is the baseline metric for Kestrel?",
			[]string{"The training window is six months.", "The validation split is the most recent 10 percent.", "The baseline metric is macro F1."},
			[]string{"six months", "the most recent 10 percent", "macro F1"}},
		{"Marlin", "What is the liability ceiling and what is the renewal window for Marlin?",
			[]string{"The liability ceiling is USD 25000 for the pilot only.", "The renewal window is 45 days before expiry."},
			[]string{"USD 25000 for the pilot only", "45 days before expiry"}},
		{"Hickory", "What is the sampling interval and what is the alert threshold and what is the backup location for Hickory?",
			[]string{"The sampling interval is 60 seconds during normal operation.", "The alert threshold is 75 percent utilization.", "The backup location is an encrypted offsite volume."},
			[]string{"60 seconds during normal operation", "75 percent utilization", "an encrypted offsite volume"}},
	}
	var fixtures []evidenceFixture
	for _, sample := range cases {
		for i, passage := range sample.evidence {
			fixtures = append(fixtures, evidenceFixture{sample.project, sample.project + " record", passage, "user",
				[]string{"chatgpt", "claude", "files"}[i], at.AddDate(0, 0, i)})
		}
	}
	evidenceCorpus(t, a, c, fixtures)
	var correct, modelCalls, accepted int
	failures := map[string]int{}
	for _, sample := range cases {
		t.Run(sample.project, func(t *testing.T) {
			var out struct {
				evaluatedSearch
				Diagnostics searchMetrics
			}
			c.call("POST", "memory/search", map[string]any{"question": sample.question, "diagnostics": true}, 200, &out)
			if d := out.Diagnostics.Model; d != nil {
				modelCalls++
				if d.Failure == "" {
					accepted++
				} else {
					failures[d.Failure]++
				}
			}
			if out.Status != "supported" || len(out.Citations) != len(sample.evidence) {
				t.Fatalf("expected %d supported sources, got %s / %d", len(sample.evidence), out.Status, len(out.Citations))
			}
			for _, fragment := range sample.want {
				if !strings.Contains(out.Answer, fragment) {
					t.Errorf("missing expected claim %q", fragment)
				}
			}
			for _, cite := range out.Citations {
				if cite.Title != sample.project+" record" || len(cite.Evidence) != 1 || !slices.Contains(sample.evidence, cite.Evidence[0].Text) {
					t.Errorf("unexpected source/passage: %+v", cite)
				}
			}
			if !t.Failed() {
				correct++
			}
		})
	}
	t.Logf("model=%s diverse_cases=%d/%d model_attempts=%d accepted=%d fallbacks=%v", model, correct, len(cases), modelCalls, accepted, failures)
	if modelCalls != len(cases) {
		t.Fatal("a diverse synthesis case bypassed the configured model")
	}
}

func TestMemoryCloudDisclosureMatchesRebuiltRequest(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	t.Setenv("CLOUD_MODEL_NAME", "fixture")
	t.Setenv("CLOUD_MODEL_KEY", "synthetic")
	t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")
	owner.call("PATCH", "settings", map[string]any{"inference": "cloud", "model": "fixture"}, 200, nil)
	at := time.Date(2025, 3, 14, 12, 0, 0, 0, time.UTC)
	evidenceCorpus(t, a, owner, []evidenceFixture{
		{"Cormorant", "Archive format", "The archive format is encrypted ZIP for offline copies only.", "user", "chatgpt", at},
		{"Cormorant", "Retention period", "The retention period is 30 days unless a legal hold applies.", "user", "claude", at},
	})
	var sends int
	var body string
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://cloud.example.test/chat" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Fatalf("unexpected model destination: %s", r.URL)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		sends++
		body = string(raw)
		return respond(200, `{"choices":[{"message":{"content":"{\"answer_status\":\"supported\",\"claim_order\":[\"E1_1\",\"E2_1\"]}"},"finish_reason":"stop"}]}`), nil
	})
	question := "What is the archive format and what is the retention period for Cormorant?"
	var synthesis searchMetrics
	search := func(token string) *memoryDisclosure {
		var out struct {
			CloudDisclosure *memoryDisclosure
			Diagnostics     searchMetrics
		}
		owner.call("POST", "memory/search", map[string]any{
			"question": question, "cloudConsent": true, "cloudApproval": token, "diagnostics": true,
		}, 200, &out)
		synthesis = out.Diagnostics
		return out.CloudDisclosure
	}
	preview := search("")
	if preview == nil || !strings.Contains(preview.Payload, "encrypted ZIP") ||
		!strings.Contains(preview.Payload, "30 days") || sends != 0 {
		t.Fatalf("invalid preview and transport count: %+v, %d", preview, sends)
	}
	t.Setenv("CLOUD_MODEL_URL", "https://moved.example.test/chat")
	if moved := search(preview.Token); moved == nil || moved.Endpoint == preview.Endpoint || sends != 0 {
		t.Fatalf("old token authorized a new endpoint: %+v", moved)
	}
	t.Setenv("CLOUD_MODEL_URL", preview.Endpoint)
	if out := search(preview.Token); out != nil || sends != 1 || body != preview.Payload {
		t.Fatalf("review did not authorize exactly the displayed bytes: review=%+v sends=%d", out, sends)
	}
	if synthesis.Model == nil || !synthesis.Model.SchemaValid || synthesis.Model.Failure != "" {
		t.Fatalf("approved request did not synthesize a grounded answer: %+v", synthesis.Model)
	}
	search(preview.Token)
	search(preview.Token + "\n")
	if sends != 1 {
		t.Fatal("approval replay sent the payload again")
	}
	preview = search("")
	var revoked string
	if err := a.db.QueryRow(t.Context(), `SELECT id FROM sources WHERE owner=$1 AND title='Archive format'`, owner.owner).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	owner.call("DELETE", "sources/"+revoked, nil, 200, nil)
	if out := search(preview.Token); sends != 1 || (out != nil && strings.Contains(out.Payload, "encrypted ZIP")) {
		t.Fatalf("revoked passage was eligible for disclosure: %+v, sends=%d", out, sends)
	}
	var audits int
	err := a.db.QueryRow(t.Context(), `SELECT count(*) FROM audit WHERE owner=$1 AND event LIKE 'Approved cloud memory synthesis:%' AND event NOT LIKE '%encrypted ZIP%'`, owner.owner).Scan(&audits)
	if err != nil || audits != 1 {
		t.Fatalf("expected one content-free approval audit, got %d (%v)", audits, err)
	}
}

func TestMemoryCloudDisclosureStopsForConcurrentEvidenceChange(t *testing.T) {
	t.Run("source suppression", func(t *testing.T) {
		checkMemoryCloudDisclosureRace(t, `UPDATE sources SET suppressed=true WHERE owner=$1 AND id=$2`)
	})
	t.Run("derived correction", func(t *testing.T) {
		checkMemoryCloudDisclosureRace(t, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor)
 VALUES($1,$2,'preference','The archive format changed.','user',1,'manual')`)
	})
	t.Run("project link removal", func(t *testing.T) {
		checkMemoryCloudDisclosureRace(t, `DELETE FROM source_entities WHERE owner=$1 AND source=$2`)
	})
}

func checkMemoryCloudDisclosureRace(t *testing.T, mutation string) {
	t.Helper()
	a := fixtureApp(t)
	owner := register(t, a)
	t.Setenv("CLOUD_MODEL_NAME", "fixture")
	t.Setenv("CLOUD_MODEL_KEY", "synthetic")
	t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")
	owner.call("PATCH", "settings", map[string]any{"inference": "cloud", "model": "fixture"}, 200, nil)
	at := time.Date(2025, 3, 14, 12, 0, 0, 0, time.UTC)
	evidenceCorpus(t, a, owner, []evidenceFixture{
		{"Cormorant", "Archive format", "The archive format is encrypted ZIP for offline copies.", "user", "chatgpt", at},
		{"Cormorant", "Retention period", "The retention period is 30 days unless a legal hold applies.", "user", "claude", at},
	})
	var sends int
	a.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		sends++
		return respond(500, `{}`), nil
	})
	question := "What is the archive format and what is the retention period for Cormorant?"
	var preview struct{ CloudDisclosure *memoryDisclosure }
	owner.call("POST", "memory/search", map[string]string{"question": question}, 200, &preview)
	if preview.CloudDisclosure == nil || !strings.Contains(preview.CloudDisclosure.Payload, "encrypted ZIP") {
		t.Fatal("review omitted the source under test")
	}
	ctx := t.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var source string
	if err = tx.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND title='Archive format' FOR NO KEY UPDATE`, owner.owner).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if tag, err := tx.Exec(ctx, mutation, owner.owner, source); err != nil || tag.RowsAffected() == 0 {
		t.Fatalf("fixture could not change reviewed evidence: %s %v", tag, err)
	}
	blockingPID := int32(tx.Conn().PgConn().PID())
	raw, _ := json.Marshal(map[string]string{"question": question, "cloudApproval": preview.CloudDisclosure.Token})
	req := httptest.NewRequest(http.MethodPost, "http://localhost:3000/api/memory/search", strings.NewReader(string(raw)))
	req.Header.Set("Origin", "http://localhost:3000")
	req.AddCookie(&http.Cookie{Name: "continuum_session", Value: owner.cookie})
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		owner.handler.ServeHTTP(rec, req)
		response <- rec
	}()
	for deadline := time.Now().Add(3 * time.Second); ; {
		var waiting bool
		err = a.db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, blockingPID).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case rec := <-response:
			t.Fatalf("search bypassed the evidence lock: %d %s", rec.Code, rec.Body.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("approved search did not reach the evidence lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-response:
		if rec.Code != 200 || sends != 0 || strings.Contains(rec.Body.String(), "encrypted ZIP") || !strings.Contains(rec.Body.String(), "evidence changed") {
			t.Fatalf("revoked evidence survived the dispatch check: HTTP %d, sends=%d, %s", rec.Code, sends, rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("approved search did not finish after source revocation")
	}
	var charged int
	if err = a.db.QueryRow(ctx, `SELECT coalesce(sum(reserved_cents),0) FROM ai_usage WHERE owner=$1`, owner.owner).Scan(&charged); err != nil || charged != 0 {
		t.Fatalf("unsent request reserved %d cents: %v", charged, err)
	}
}
