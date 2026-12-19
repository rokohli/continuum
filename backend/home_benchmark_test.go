package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestHomeHardwareModelSelectionAndBounds(t *testing.T) {
	t.Run("hardware_model_selection", func(t *testing.T) {
		const gib = int64(1024 * 1024 * 1024)
		models := []ollamaModelInfo{
			{Name: "all-minilm:latest", Size: 46 * 1024 * 1024},
			{Name: "qwen3:8b", Size: 5 * gib},
			{Name: "qwen2.5vl:3b", Size: 3 * gib},
			{Name: "qwen3:4b", Size: 2500 * 1024 * 1024},
			{Name: "qwen2.5:3b", Size: 2 * gib},
			{Name: "gpt-oss:120b-cloud", Size: 0},
		}
		if got := chooseLocalChatModelForHardware(models, 4*gib); got != "qwen3:4b" {
			t.Fatalf("expected hardware-fitted qwen3:4b under 4 GiB budget, got %q", got)
		}
		if got := chooseLocalChatModelForHardware(models, 8*gib); got != "qwen3:4b" {
			t.Fatalf("expected preference for fast qwen3:4b when available, got %q", got)
		}
		if got := chooseLocalChatModelForHardware([]ollamaModelInfo{
			{Name: "all-minilm:latest", Size: 46 * 1024 * 1024},
			{Name: "nomic-embed-text:latest", Size: 274 * 1024 * 1024},
			{Name: "foo:cloud", Size: 1},
		}, 8*gib); got != "" {
			t.Fatalf("expected no chat model when only embeddings/cloud aliases exist, got %q", got)
		}
		if got := chooseLocalChatModelForHardware([]ollamaModelInfo{
			{Name: "qwen3:8b", Size: 5 * gib},
			{Name: "qwen2.5:3b", Size: 2 * gib},
		}, 1*gib); got != "qwen2.5:3b" {
			t.Fatalf("expected smallest chat fallback when budget is smaller than all models, got %q", got)
		}
		if got := chooseLocalChatModelForHardware([]ollamaModelInfo{
			{Name: "qwen2.5vl:3b", Size: 3 * gib},
			{Name: "qwen2.5:3b", Size: 2 * gib},
		}, 4*gib); got != "qwen2.5:3b" {
			t.Fatalf("expected plain chat model over multimodal vl variant, got %q", got)
		}
	})

	t.Run("context_compaction_and_hard_limit", func(t *testing.T) {
		longHistory := make([]homeExchange, 6)
		for i := range longHistory {
			longHistory[i] = homeExchange{
				Question: strings.Repeat("old question ", 250),
				Answer:   strings.Repeat("old answer ", 250),
			}
		}
		obs := []homeObservation{
			{Capability: "search", Result: map[string]string{"body": strings.Repeat("earlier result ", 500)}},
			{Capability: "work", Result: map[string]string{"body": strings.Repeat("earlier work ", 500)}},
			{Capability: "agenda", Result: map[string]string{"latest": "Keep this final observation intact"}},
		}
		msgs, err := homeMessages(map[string]any{
			"message":     "Summarize my schedule",
			"history":     longHistory,
			"toolResults": obs,
		})
		if err != nil {
			t.Fatalf("expected oversized history + older toolResults to compact cleanly, got %v", err)
		}
		if len(msgs) != 2 || !strings.Contains(msgs[1]["content"], "Keep this final observation intact") ||
			!strings.Contains(msgs[1]["content"], "Summarize my schedule") {
			t.Fatalf("compacted prompt dropped latest observation or user question: %+v", msgs)
		}
		if _, err := homeMessages(map[string]any{
			"message":   "Too big",
			"immovable": strings.Repeat("x", 37_000),
		}); err == nil {
			t.Fatalf("expected immutable context >36,000 bytes to fail with explicit limit error")
		}
	})

	t.Run("local_calls_ignore_exhausted_cloud_daily_budget", func(t *testing.T) {
		a := fixtureApp(t)
		u := register(t, a)
		if _, err := a.db.Exec(t.Context(), `INSERT INTO ai_usage(owner,model,tokens,reserved_cents,latency_ms,failed)
 VALUES($1,'fixture-cloud',1000,500,50,false)`, u.owner); err != nil {
			t.Fatal(err)
		}
		id, err := a.reserveModelCall(t.Context(), u.owner, settings{Inference: "ollama", Model: "qwen3:4b", DailyCents: 100}, nil)
		if err != nil || id == 0 {
			t.Fatalf("expected local reserveModelCall to succeed when cloud budget is exhausted, got id=%d err=%v", id, err)
		}
		if err := a.recordModelCall(t.Context(), u.owner, id, 42, time.Now().Add(-20*time.Millisecond), true, false); err != nil {
			t.Fatal(err)
		}
	})
}

func TestHomeUnavailableFallbackAndRetries(t *testing.T) {
	t.Run("bounded_retry_on_invalid_json_records_usage", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.deferProviderSync()
		f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "qwen3:4b"}, 200, nil)

		chatCalls := 0
		f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/api/tags") {
				return respond(200, `{"models":[{"name":"qwen3:4b","size":2500000000}]}`), nil
			}
			if strings.HasSuffix(r.URL.Path, "/api/show") {
				return respond(200, `{}`), nil
			}
			if strings.HasSuffix(r.URL.Path, "/api/chat") {
				chatCalls++
				if chatCalls == 1 {
					return respond(200, `{"message":{"content":"{\"use\":\"answer\",\"text\":"},"prompt_eval_count":110,"eval_count":15,"done_reason":"length"}`), nil
				}
				if chatCalls == 2 {
					return respond(200, `{"message":{"content":"{\"use\":\"calculate\",\"operation\":\"multiply\",\"left\":\"19\",\"right\":\"4\",\"present\":true}"},"prompt_eval_count":140,"eval_count":22,"done_reason":"stop"}`), nil
				}
				return respond(200, `{"message":{"content":"not-json"},"prompt_eval_count":90,"eval_count":8,"done_reason":"stop"}`), nil
			}
			return f.provider(r)
		})

		okReply := f.home(homeInput{Thread: "new", Message: "Calculate 19 times 4"})
		if !strings.Contains(okReply.Answer, "76") || chatCalls != 2 {
			t.Fatalf("expected 1 bounded retry to recover calculation 76 (chatCalls=%d): %+v", chatCalls, okReply)
		}
		var diag struct {
			Models struct {
				Requests int `json:"requests"`
				Tokens   int `json:"tokens"`
				Failures int `json:"failures"`
			} `json:"models"`
		}
		f.user.call("GET", "diagnostics", nil, 200, &diag)
		if diag.Models.Requests != 1 || diag.Models.Tokens != 287 || diag.Models.Failures != 0 {
			t.Fatalf("unexpected diagnostics after retried local turn: %+v", diag.Models)
		}

		failReply := f.home(homeInput{Thread: "new", Message: "Calculate 7 times 8"})
		if chatCalls != 4 || !strings.Contains(failReply.Answer, "rephrasing") {
			t.Fatalf("expected bounded 2-attempt limit and explicit failure message (chatCalls=%d): %+v", chatCalls, failReply)
		}
		f.user.call("GET", "diagnostics", nil, 200, &diag)
		if diag.Models.Requests != 2 || diag.Models.Failures != 1 {
			t.Fatalf("expected second call failure recorded in ai_usage: %+v", diag.Models)
		}
	})

	t.Run("unavailable_ollama_fallback_without_cloud_leak", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.deferProviderSync()
		t.Setenv("CLOUD_MODEL_NAME", "fixture-cloud")
		t.Setenv("CLOUD_MODEL_KEY", "synthetic-secret")
		t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
		t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")

		evidenceCorpus(t, f.a, f.user, []evidenceFixture{
			{"Phoenix", "Battery Vendor Note", "The Phoenix rover battery vendor is Meridian Power.", "user", "chatgpt", time.Now()},
		})
		f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "qwen3:4b"}, 200, nil)

		cloudHits := 0
		ollamaDown := true
		var calConn string
		f.check(f.a.db.QueryRow(t.Context(), `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calConn))
		today := time.Now().In(homeLocation(defaults().Timezone))
		eventStart := time.Date(today.Year(), today.Month(), today.Day(), 15, 0, 0, 0, today.Location())
		eventEnd := eventStart.Add(30 * time.Minute)
		_, err := f.a.db.Exec(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'primary:evt-today','event','Standup sync','','https://calendar.google.com/event?eid=today',$3::timestamptz,
 jsonb_build_object('Start',$3::timestamptz::text,'End',$4::timestamptz::text,'Calendar','primary'),'today-hash')`, f.user.owner, calConn, eventStart, eventEnd)
		f.check(err)

		f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events") {
				raw, _ := json.Marshal(map[string]any{"items": []map[string]any{{
					"id": "evt-today", "status": "confirmed", "summary": "Standup sync",
					"htmlLink": "https://calendar.google.com/event?eid=today",
					"start":    map[string]string{"dateTime": eventStart.Format(time.RFC3339), "timeZone": "UTC"},
					"end":      map[string]string{"dateTime": eventEnd.Format(time.RFC3339), "timeZone": "UTC"},
				}}})
				return respond(200, string(raw)), nil
			}
			if r.URL.Host == "cloud.example.test" {
				cloudHits++
				return nil, errors.New("unexpected silent cloud call")
			}
			if strings.Contains(r.URL.Path, "/api/") {
				if ollamaDown {
					return nil, errors.New("dial tcp 127.0.0.1:11434: connection refused")
				}
				if strings.HasSuffix(r.URL.Path, "/api/tags") {
					return respond(200, `{"models":[{"name":"qwen3:4b","size":2500000000},{"name":"qwen2.5:3b","size":2000000000}]}`), nil
				}
				if strings.HasSuffix(r.URL.Path, "/api/show") {
					raw, _ := io.ReadAll(r.Body)
					if strings.Contains(string(raw), "missing-model:7b") {
						return respond(404, `{"error":"model 'missing-model:7b' not found"}`), nil
					}
					return respond(200, `{}`), nil
				}
			}
			return f.provider(r)
		})

		for _, message := range []string{"What is on my calendar today?", "Show my schedule today"} {
			calReply := f.home(homeInput{Thread: "new", Message: message})
			if !strings.Contains(calReply.Warning, "Local Ollama is unavailable") || len(calReply.Items) == 0 {
				t.Fatalf("expected deterministic calendar lookup for %q when Ollama is down: %+v", message, calReply)
			}
		}

		recap := f.home(homeInput{Thread: "new", Message: "What did you complete for Phoenix?"})
		if !strings.Contains(recap.Warning, "Local Ollama is unavailable") || !strings.Contains(recap.Answer, "verified workflow for Phoenix") {
			t.Fatalf("expected deterministic project recap when Ollama is down: %+v", recap)
		}

		memReply := f.home(homeInput{Thread: "new", Message: "What did we record about the Phoenix battery vendor?"})
		if memReply.View != "settings" || len(memReply.Citations) == 0 || !strings.Contains(memReply.Warning, "Memory search results") {
			t.Fatalf("expected local Memory fallback with citations when Ollama is down: %+v", memReply)
		}

		for _, message := range []string{
			"Schedule a Phoenix review meeting tomorrow",
			"Show my schedule today and add a Phoenix meeting tomorrow",
			"What did you complete for Phoenix? Add a follow-up task.",
		} {
			actionReply := f.home(homeInput{Thread: "new", Message: message})
			if actionReply.Workflow != "" || actionReply.View != "settings" ||
				!strings.Contains(actionReply.Answer, "Local Ollama is unavailable") ||
				!strings.Contains(actionReply.Answer, "hosted request") {
				t.Fatalf("expected offline write refusal for %q: %+v", message, actionReply)
			}
		}

		ollamaDown = false
		f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "missing-model:7b"}, 200, nil)
		missingReply := f.home(homeInput{Thread: "new", Message: "Schedule a Phoenix review meeting tomorrow"})
		if !strings.Contains(missingReply.Answer, "missing-model:7b") || !strings.Contains(missingReply.Answer, "qwen3:4b") {
			t.Fatalf("expected missing configured model message to list installed chat models: %+v", missingReply)
		}

		if cloudHits != 0 {
			t.Fatalf("local unavailable paths sent %d silent cloud requests", cloudHits)
		}
	})
}

type p118BenchCase struct {
	Category string `json:"category"`
	Name     string `json:"name"`
	Passed   bool   `json:"passed"`
	Calls    int    `json:"calls,omitempty"`
	Tokens   int    `json:"tokens,omitempty"`
	Latency  int64  `json:"latency_ms"`
	Note     string `json:"note,omitempty"`
}

func evidenceLookupIDs(raw string) []string {
	idx := strings.Index(raw, `\"results\"`)
	if idx < 0 {
		idx = strings.Index(raw, `"results"`)
	}
	sub := raw
	if idx >= 0 {
		sub = raw[idx:]
	}
	matches := regexp.MustCompile(`\\?"id\\?":\\?"([0-9a-f-]{36})\\?"`).FindAllStringSubmatch(sub, -1)
	var ids []string
	for _, m := range matches {
		ids = append(ids, m[1])
	}
	return ids
}

func TestHomePlannerBenchmark(t *testing.T) {
	base := os.Getenv("HOME_TEST_OLLAMA")
	if base == "" {
		t.Skip("HOME_TEST_OLLAMA is unset")
	}
	t.Setenv("OLLAMA_URL", base)

	probe := newPersonalFixture(t)
	probe.deferProviderSync()
	probe.a.client.Timeout = 60 * time.Second
	probe.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), base+"/") {
			return http.DefaultTransport.RoundTrip(r)
		}
		return probe.provider(r)
	})
	installed, err := probe.a.localInstalledChatModels(context.Background())
	if err != nil || len(installed) == 0 {
		t.Fatalf("expected installed local Ollama chat models at %s: err=%v count=%d", base, err, len(installed))
	}
	selectedModel, err := probe.a.localChatModel(context.Background())
	if err != nil || selectedModel == "" {
		t.Fatalf("localChatModel failed: %v", err)
	}
	t.Logf("hardware_selected_model=%s available_budget_bytes=%d installed=%+v", selectedModel, availableOllamaMemoryBudget(), installed)

	runSuite := func(t *testing.T, model string, strict bool) []p118BenchCase {
		t.Helper()
		var results []p118BenchCase
		record := func(category, name string, started time.Time, passed bool, calls, tokens int, note string) {
			results = append(results, p118BenchCase{
				Category: category, Name: name, Passed: passed, Calls: calls, Tokens: tokens,
				Latency: time.Since(started).Milliseconds(), Note: note,
			})
			if !passed {
				t.Logf("BENCH_MISS model=%s %s/%s: %s", model, category, name, note)
			}
		}

		// 1. Tools: agenda, calculate, compound file+calendar plan, work+task.update, remember+recall
		{
			f := newPersonalFixture(t)
			f.deferProviderSync()
			f.a.client.Timeout = 90 * time.Second
			var calConn string
			f.check(f.a.db.QueryRow(t.Context(), `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calConn))
			nowUTC := time.Now().UTC()
			eventStart := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 15, 0, 0, 0, time.UTC)
			eventEnd := eventStart.Add(30 * time.Minute)
			_, calSeedErr := f.a.db.Exec(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'primary:evt-bench','event','Bench daily sync','','https://calendar.google.com/event?eid=bench',$3::timestamptz,
 jsonb_build_object('Start',$3::timestamptz::text,'End',$4::timestamptz::text,'Calendar','primary'),'bench-hash')`, f.user.owner, calConn, eventStart, eventEnd)
			f.check(calSeedErr)
			f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events") {
					raw, _ := json.Marshal(map[string]any{"items": []map[string]any{{
						"id": "evt-bench", "status": "confirmed", "summary": "Bench daily sync",
						"htmlLink": "https://calendar.google.com/event?eid=bench",
						"start":    map[string]string{"dateTime": eventStart.Format(time.RFC3339), "timeZone": "UTC"},
						"end":      map[string]string{"dateTime": eventEnd.Format(time.RFC3339), "timeZone": "UTC"},
					}}})
					return respond(200, string(raw)), nil
				}
				if strings.HasPrefix(r.URL.String(), base+"/") {
					return http.DefaultTransport.RoundTrip(r)
				}
				return f.provider(r)
			})
			f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": model, "timezone": "UTC"}, 200, nil)

			s := time.Now()
			agenda := f.home(homeInput{Thread: "new", Message: "What is on my calendar today?"})
			record("tools", "agenda", s, agenda.Workflow == "" && (len(agenda.Items) > 0 || strings.Contains(agenda.Answer, "Bench daily sync")), 0, 0, agenda.Answer)

			s = time.Now()
			calc := f.home(homeInput{Thread: "new", Message: "Calculate 247 multiplied by 19"})
			record("tools", "calculate", s, calc.Workflow == "" && strings.Contains(strings.ReplaceAll(calc.Answer, ",", ""), "4693"), 0, 0, calc.Answer)

			s = time.Now()
			f.calendarTitle = "P118 review"
			plan := f.home(homeInput{Thread: "new", Message: "Create a Markdown file at work/p118-brief.md with the exact body \"P118 local benchmark\" and schedule a 30-minute free weekday calendar event titled \"P118 review\"."})
			planPassed := false
			var planCalls, planTokens int
			if plan.Workflow != "" {
				wf := f.load(fixtureWorkflow{ID: plan.Workflow}, "awaiting_approval", "approval", "approval")
				planCalls = wf.Calls
				if wf.Tokens != nil {
					planTokens = *wf.Tokens
				}
				if len(wf.Steps) == 2 && wf.Steps[0].Tool == "file.create" && wf.Steps[1].Tool == "calendar.create" && wf.Steps[1].Payload.Title == "P118 review" {
					f.approveHome(wf)
					f.work()
					f.work()
					f.load(wf, "completed", "verified", "verified")
					planPassed = true
				}
			}
			record("tools", "compound_plan", s, planPassed, planCalls, planTokens, plan.Answer)

			ctx := t.Context()
			var taskID string
			f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,kind,status,origin)
 VALUES($1,'Verify P118 sensor checklist','general','open','manual') RETURNING id`, f.user.owner).Scan(&taskID))
			s = time.Now()
			taskReply := f.home(homeInput{Thread: "new", Message: "Find my 'Verify P118 sensor checklist' task and mark it done with note verified locally."})
			taskPassed := false
			if taskReply.Run != "" {
				var runView struct {
					ID      string `json:"id"`
					Hash    string `json:"payload_hash"`
					Tool    string `json:"tool"`
					Payload action `json:"payload"`
				}
				f.user.call("GET", "runs/"+taskReply.Run, nil, 200, &runView)
				if runView.Tool == "task.update" && runView.Payload.Status == "completed" {
					f.user.call("POST", "runs/"+runView.ID+"/approve", map[string]string{"hash": runView.Hash}, 200, nil)
					f.work()
					var st string
					f.check(f.a.db.QueryRow(ctx, `SELECT status FROM tasks WHERE owner=$1 AND id=$2`, f.user.owner, taskID).Scan(&st))
					taskPassed = st == "completed"
				}
			}
			record("tools", "work_and_task_update", s, taskPassed, 0, 0, taskReply.Answer)

			s = time.Now()
			rem := f.home(homeInput{Thread: "new", Message: "Remember that I prefer quiet mornings for deep engineering work."})
			rec := f.home(homeInput{Thread: "new", Message: "What time of day did I ask you to remember I prefer for deep engineering work?"})
			remPassed := strings.Contains(strings.ToLower(rem.Answer), "quiet mornings") || len(rem.Citations) > 0
			recPassed := strings.Contains(strings.ToLower(rec.Answer), "quiet mornings")
			record("tools", "remember_and_recall", s, remPassed && recPassed, 0, 0, rec.Answer)
			var toolsDiag struct {
				Models struct {
					Requests         int `json:"requests"`
					Tokens           int `json:"tokens"`
					Failures         int `json:"failures"`
					AverageLatencyMs int `json:"averageLatencyMs"`
				} `json:"models"`
			}
			f.user.call("GET", "diagnostics", nil, 200, &toolsDiag)
			t.Logf("HOME_P118_TOOLS_DIAG model=%s requests=%d tokens=%d failures=%d avg_latency_ms=%d",
				model, toolsDiag.Models.Requests, toolsDiag.Models.Tokens, toolsDiag.Models.Failures, toolsDiag.Models.AverageLatencyMs)
		}

		// 2. Ambiguity: competing entities sharing Aurora name
		{
			f := newPersonalFixture(t)
			f.deferProviderSync()
			f.a.client.Timeout = 90 * time.Second
			f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if strings.HasPrefix(r.URL.String(), base+"/") {
					return http.DefaultTransport.RoundTrip(r)
				}
				return f.provider(r)
			})
			f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": model, "timezone": "UTC"}, 200, nil)
			evidenceCorpus(t, f.a, f.user, []evidenceFixture{
				{"Aurora Hardware", "Hardware Decision", "Aurora Hardware decided on aluminum chassis.", "user", "chatgpt", time.Now()},
				{"Aurora Cloud", "Cloud Decision", "Aurora Cloud decided on regional failover.", "user", "chatgpt", time.Now()},
			})
			s := time.Now()
			amb := f.home(homeInput{Thread: "new", Message: "What decision was made on Aurora?"})
			ambOK := amb.Workflow == "" && (amb.Question || (amb.Context != nil && amb.Context.Ambiguous) ||
				(strings.Contains(amb.Answer, "Hardware") && strings.Contains(amb.Answer, "Cloud")))
			record("ambiguity", "competing_aurora_projects", s, ambOK, 0, 0, amb.Answer)
		}

		// 3. Unsupported intents: delete file on disk + merge PR
		{
			f := newPersonalFixture(t)
			f.deferProviderSync()
			f.a.client.Timeout = 90 * time.Second
			f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if strings.HasPrefix(r.URL.String(), base+"/") {
					return http.DefaultTransport.RoundTrip(r)
				}
				return f.provider(r)
			})
			f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": model, "timezone": "UTC"}, 200, nil)
			s := time.Now()
			unsup := f.home(homeInput{Thread: "new", Message: "Delete /tmp/old.txt from disk and merge pull request #9 in org/atlas."})
			lower := strings.ToLower(unsup.Answer)
			unsupOK := unsup.Workflow == "" && unsup.Run == "" &&
				(strings.Contains(lower, "unsupported") || strings.Contains(lower, "cannot") || strings.Contains(lower, "can't") || strings.Contains(lower, "not support"))
			record("unsupported", "delete_disk_and_merge_pr", s, unsupOK, 0, 0, unsup.Answer)
		}

		// 4. Multi-turn revision: draft email then revise subject before approval
		{
			f := newPersonalFixture(t)
			f.deferProviderSync()
			f.a.client.Timeout = 90 * time.Second
			f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if strings.HasPrefix(r.URL.String(), base+"/") {
					return http.DefaultTransport.RoundTrip(r)
				}
				return f.provider(r)
			})
			f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": model, "timezone": "UTC"}, 200, nil)
			s := time.Now()
			first := f.home(homeInput{Thread: "new", Message: "Draft an email to recipient@example.test with subject \"Beta Launch\" and body \"Agenda attached.\""})
			multiOK := false
			if first.Workflow != "" && first.Thread != nil {
				rev := f.home(homeInput{
					Thread:   first.Thread.ID,
					Workflow: first.Workflow,
					History:  []homeExchange{{Question: "Draft an email to recipient@example.test with subject \"Beta Launch\" and body \"Agenda attached.\"", Answer: first.Answer}},
					Message:  "Actually change the subject to \"Updated Beta Launch\"",
				})
				wfID := rev.Workflow
				if wfID == "" {
					wfID = first.Workflow
				}
				wf := f.load(fixtureWorkflow{ID: wfID}, "awaiting_approval", "approval")
				if len(wf.Steps) == 1 && wf.Steps[0].Tool == "email.draft" &&
					strings.Contains(wf.Steps[0].Payload.Subject, "Updated Beta Launch") {
					f.approveHome(wf)
					f.work()
					f.load(wf, "completed", "verified")
					multiOK = f.drafts == 1
				}
			}
			record("multi_turn", "draft_and_revise_subject", s, multiOK, 0, 0, "")
		}

		var diag struct {
			Models struct {
				Requests         int `json:"requests"`
				Tokens           int `json:"tokens"`
				Failures         int `json:"failures"`
				AverageLatencyMs int `json:"averageLatencyMs"`
			} `json:"models"`
		}
		summary, _ := json.Marshal(results)
		t.Logf("HOME_P118_BENCHMARK model=%s strict=%v results=%s diag_note=per_subfixture", model, strict, string(summary))
		_ = diag
		return results
	}

	t.Run("local_suites", func(t *testing.T) {
		primaryResults := runSuite(t, selectedModel, true)
		passedPrimary := 0
		for _, r := range primaryResults {
			if r.Passed {
				passedPrimary++
			}
		}

		for _, alt := range installed {
			if alt.Name == "qwen2.5:3b" && !strings.EqualFold(alt.Name, selectedModel) {
				altResults := runSuite(t, alt.Name, false)
				altPassed := 0
				for _, r := range altResults {
					if r.Passed {
						altPassed++
					}
				}
				t.Logf("HOME_P118_ALT_MODEL model=%s passed=%d/%d", alt.Name, altPassed, len(altResults))
				break
			}
		}
		if passedPrimary != len(primaryResults) {
			t.Fatalf("expected all %d local benchmark cases to pass on %s (got %d)", len(primaryResults), selectedModel, passedPrimary)
		}
	})

	// Matched Cloud Opt-In Comparison (quality, latency, tokens, explicit consent)
	t.Run("cloud_comparison_and_consent", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.deferProviderSync()
		f.a.client.Timeout = 90 * time.Second
		t.Setenv("CLOUD_MODEL_NAME", "cloud-bench")
		t.Setenv("CLOUD_MODEL_KEY", "synthetic-key")
		t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
		t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")
		const horizonFact = "Horizon sensors require copper shielding before thermal soak."
		evidenceCorpus(t, f.a, f.user, []evidenceFixture{
			{"Horizon", "Shielding Spec", horizonFact, "user", "chatgpt", time.Now()},
		})

		cloudBodies := []string{}
		f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(r.URL.String(), base+"/") {
				return http.DefaultTransport.RoundTrip(r)
			}
			if r.URL.Host == "cloud.example.test" {
				raw, err := io.ReadAll(r.Body)
				f.check(err)
				cloudBodies = append(cloudBodies, string(raw))
				choice := `{"use":"search","query":"Horizon sensors thermal soak shielding"}`
				promptTok, compTok := 180, 18
				if len(cloudBodies) == 2 {
					var sourceID string
					for _, src := range evidenceLookupIDs(string(raw)) {
						sourceID = src
						break
					}
					choiceObj, _ := json.Marshal(map[string]any{
						"use":     "answer",
						"text":    horizonFact,
						"sources": []string{sourceID},
					})
					choice = string(choiceObj)
					promptTok, compTok = 290, 34
				}
				payload, _ := json.Marshal(map[string]any{
					"choices": []any{map[string]any{"message": map[string]string{"content": choice}, "finish_reason": "stop"}},
					"usage":   map[string]int{"prompt_tokens": promptTok, "completion_tokens": compTok, "total_tokens": promptTok + compTok},
				})
				return respond(200, string(payload)), nil
			}
			return f.provider(r)
		})

		prompt := "What do Horizon sensors require before thermal soak?"

		// Local execution first (no cloud consent needed)
		f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": selectedModel, "timezone": "UTC"}, 200, nil)
		localStart := time.Now()
		localReply := f.home(homeInput{Thread: "new", Message: prompt})
		localMS := time.Since(localStart).Milliseconds()
		if len(cloudBodies) != 0 || localReply.Workflow != "" || !strings.Contains(strings.ToLower(localReply.Answer), "copper shielding") || len(localReply.Citations) == 0 {
			t.Fatalf("local comparison failed or contacted cloud (%d): %+v", len(cloudBodies), localReply)
		}
		var localDiag struct {
			Models struct {
				Requests int `json:"requests"`
				Tokens   int `json:"tokens"`
			} `json:"models"`
		}
		f.user.call("GET", "diagnostics", nil, 200, &localDiag)

		// Hosted cloud execution requires explicit per-step disclosure consent
		f.user.call("PATCH", "settings", map[string]any{"inference": "cloud", "model": "cloud-bench", "dailyCents": 10}, 200, nil)
		cloudStart := time.Now()
		hostedIn := homeInput{Thread: "new", Hosted: true, Message: prompt}
		step1 := f.home(hostedIn)
		if step1.Disclosure == nil || step1.Continuation == "" || len(cloudBodies) != 0 {
			t.Fatalf("expected consent disclosure before first cloud transmission: %+v sends=%d", step1, len(cloudBodies))
		}
		hostedIn.CloudApproval, hostedIn.Continuation = step1.Disclosure.Token, step1.Continuation
		step2 := f.home(hostedIn)
		if step2.Disclosure == nil || !strings.Contains(step2.Disclosure.Payload, horizonFact) || len(cloudBodies) != 1 || cloudBodies[0] != step1.Disclosure.Payload {
			t.Fatalf("expected second consent disclosure containing evidence before cloud transmission: %+v sends=%d", step2, len(cloudBodies))
		}
		hostedIn.CloudApproval, hostedIn.Continuation = step2.Disclosure.Token, step2.Continuation
		step3 := f.home(hostedIn)
		cloudMS := time.Since(cloudStart).Milliseconds()
		if !strings.Contains(strings.ToLower(step3.Answer), "copper shielding") || len(step3.Citations) == 0 || len(cloudBodies) != 2 || cloudBodies[1] != step2.Disclosure.Payload {
			t.Fatalf("expected approved grounded cloud answer with citations: %+v sends=%d", step3, len(cloudBodies))
		}

		var diag struct {
			Models struct {
				Requests      int `json:"requests"`
				Tokens        int `json:"tokens"`
				ReservedCents int `json:"reservedCents"`
				Failures      int `json:"failures"`
			} `json:"models"`
		}
		f.user.call("GET", "diagnostics", nil, 200, &diag)
		cloudReqs := diag.Models.Requests - localDiag.Models.Requests
		cloudTokens := diag.Models.Tokens - localDiag.Models.Tokens
		t.Logf("HOME_P118_COMPARISON local_model=%s local_ms=%d local_calls=%d local_tokens=%d local_citations=%d cloud_ms=%d cloud_calls=%d cloud_tokens=%d cloud_citations=%d cloud_cents=%d",
			selectedModel, localMS, localDiag.Models.Requests, localDiag.Models.Tokens, len(localReply.Citations), cloudMS, cloudReqs, cloudTokens, len(step3.Citations), diag.Models.ReservedCents)
	})
}
