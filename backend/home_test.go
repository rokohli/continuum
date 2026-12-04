//go:build linux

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

func (f *personalFixture) home(in homeInput) homeReply {
	f.t.Helper()
	var reply homeReply
	f.user.call("POST", "assistant/turn", in, 200, &reply)
	return reply
}

func (f *personalFixture) approveHome(p fixtureWorkflow) {
	f.t.Helper()
	var review struct {
		Hash string `json:"plan_hash"`
	}
	f.user.call("GET", "workflows/"+p.ID, nil, 200, &review)
	p.Hash = review.Hash
	f.decide(p, "approve", 200)
}

func homeModelResponse(content string) *http.Response {
	raw, _ := json.Marshal(map[string]any{"message": map[string]string{"content": content}, "done_reason": "stop",
		"prompt_eval_count": 100, "eval_count": 50})
	return respond(200, string(raw))
}

func TestHomeComposesRepairsAndVerifies(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	const file = "work/field-log.md"
	const original = "# Field log\nKeep the baseline.\n"
	f.check(os.WriteFile(filepath.Join(f.root, file), []byte(original), 0600))
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	model := []struct{ want, output string }{
		{"Put the reed count", `{"use":"read","path":"work/field-log.md"}`},
		{"Keep the baseline.", `{"use":"plan","steps":[{"tool":"file.edit","payload":{"file":{"path":"work/field-log.md"},"body":"# Field log\nKeep the baseline.\nReeds: 12\n"}},{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-01T15:00:00Z","timezone":"UTC"},"durationMinutes":25}]}`},
		{"conflicts with a calendar event", `{"use":"plan","steps":[{"tool":"file.edit","payload":{"file":{"path":"work/field-log.md"},"body":"# Field log\nKeep the baseline.\nReeds: 12\n"}},{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-01T16:00:00Z","timezone":"UTC"},"durationMinutes":25}]}`},
		{"pendingWorkflow", `{"use":"read","path":"work/field-log.md"}`},
		{"Keep the baseline.", `{"use":"revise","steps":[{"tool":"file.edit","payload":{"file":{"path":"work/field-log.md"},"body":"# Field log\nKeep the baseline.\nReeds: 14\n"}},{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-01T16:00:00Z","timezone":"UTC"},"durationMinutes":25}]}`},
		{"Did both go through?", `{"use":"status"}`},
		{"The workflow status is completed.", `{"use":"show","result":1}`},
	}
	f.conflict = true
	calls := 0
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "localhost:11434" {
			if strings.HasSuffix(r.URL.Path, "/freeBusy") {
				var slot struct{ TimeMin string }
				f.check(json.NewDecoder(r.Body).Decode(&slot))
				f.conflict = slot.TimeMin == "2030-04-01T15:00:00Z"
			}
			return f.provider(r)
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"remote:cloud"},{"name":"all-minilm:latest"},{"name":"local-fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			var req struct {
				Model    string
				Messages []struct{ Content string }
			}
			f.check(json.NewDecoder(r.Body).Decode(&req))
			if req.Model != "local-fixture" || calls >= len(model) || !strings.Contains(req.Messages[1].Content, model[calls].want) {
				t.Fatalf("missing adaptive model context at call %d: %+v", calls+1, req)
			}
			output := model[calls].output
			calls++
			return homeModelResponse(output), nil
		default:
			t.Fatalf("unexpected model endpoint %s", r.URL.Path)
			return nil, nil
		}
	})
	in := homeInput{Message: "Put the reed count (12) at the end of work/field-log.md, then hold 25 minutes for Review Atlas at 15:00 UTC on April 1, 2030. An hour later also works."}
	first := f.home(in)
	if first.Workflow == "" {
		t.Fatalf("Home did not prepare the repaired plan: %+v", first)
	}
	p := f.load(fixtureWorkflow{ID: first.Workflow}, "awaiting_approval", "approval", "approval")
	contents, err := os.ReadFile(filepath.Join(f.root, file))
	f.check(err)
	if p.Calls != 3 || p.Tokens == nil || *p.Tokens != 450 || string(contents) != original || f.writes != 0 ||
		p.Steps[1].Payload.Start != "2030-04-01T16:00:00Z" || p.Steps[1].Payload.End != "2030-04-01T16:25:00Z" {
		t.Fatalf("workflow was executed early or did not use the repaired slot: %+v", p)
	}
	next := f.home(homeInput{Message: "Actually it was 14. Leave the hold as proposed.", Workflow: p.ID,
		History: []homeExchange{{Question: in.Message, Answer: first.Answer}}})
	if next.Workflow == "" || next.Replaces != p.ID {
		t.Fatalf("follow-up failed to replace the pending proposal: %+v", next)
	}
	f.load(p, "cancelled", "cancelled", "cancelled")
	revised := f.load(fixtureWorkflow{ID: next.Workflow}, "awaiting_approval", "approval", "approval")
	f.decide(p, "approve", 409)
	f.approveHome(revised)
	f.work()
	f.work()
	f.load(revised, "completed", "verified", "verified")
	contents, err = os.ReadFile(filepath.Join(f.root, file))
	f.check(err)
	if string(contents) != original+"Reeds: 14\n" || f.writes != 1 || f.reads != 1 {
		t.Fatalf("outcome mismatch: file=%q writes=%d readbacks=%d", contents, f.writes, f.reads)
	}
	status := f.home(homeInput{Message: "Did both go through?", Workflow: revised.ID})
	if !strings.Contains(status.Answer, "completed") || len(status.Items) != 2 {
		t.Fatalf("follow-up lost the verified outcomes: %+v", status)
	}
}

func TestHomeRetrievesMemoryAndComposesADraft(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	const detail = "The Otter field scanner needs a new gasket."
	var id string
	f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'otter-fixture','local_file','Otter field scanner notes',$3,'',now(),'{}','gasket-fixture') RETURNING id`, f.user.owner, f.files, detail).Scan(&id))
	tx, err := f.a.db.Begin(t.Context())
	f.check(err)
	f.check(linkImportProject(t.Context(), tx, f.user.owner, id, "Otter", "confirmed"))
	f.check(tx.Commit(t.Context()))

	modelCalls := 0
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "localhost:11434" {
			return f.provider(r)
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			modelCalls++
			if modelCalls == 1 {
				return homeModelResponse(`{"use":"search","project":"Otter","query":"Otter field scanner","provider":"files"}`), nil
			}
			var request struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&request))
			if modelCalls != 2 || !strings.Contains(request.Messages[1].Content, detail) {
				t.Fatal("retrieved project evidence never reached the planner")
			}
			plan, _ := json.Marshal(homeChoice{Use: "plan", Sources: []string{id}, Steps: []workflowStepInput{
				{Tool: "file.create", Payload: action{File: &fileAction{Path: "work/otter.md"}, Body: detail}},
				{Tool: "email.draft", Payload: action{To: "recipient@example.test", Subject: "Otter replacement", Body: detail}},
			}})
			return homeModelResponse(string(plan)), nil
		default:
			t.Fatalf("unexpected model request %s", r.URL.Path)
			return nil, nil
		}
	})
	reply := f.home(homeInput{Message: "What part does the Otter scanner need? Put the answer in a new work/otter.md and prepare a draft to recipient@example.test about replacing that part."})
	if reply.Workflow == "" {
		t.Fatalf("Home did not prepare the grounded draft: %+v", reply)
	}
	p := f.load(fixtureWorkflow{ID: reply.Workflow}, "awaiting_approval", "approval", "approval")
	if p.Evidence["project"] != "Otter" || p.Steps[0].Payload.Body != detail || p.Steps[1].Payload.Body != detail || f.drafts != 0 {
		t.Fatalf("unexpected proposal or premature provider write: %+v", p)
	}
	f.approveHome(p)
	f.work()
	f.work()
	f.load(p, "completed", "verified", "verified")
	if f.drafts != 1 {
		t.Fatalf("expected exactly one verified draft, got %d", f.drafts)
	}
}

func TestHomeCloudRequiresTurnConsent(t *testing.T) {
	f := newPersonalFixture(t)
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	t.Setenv("CLOUD_MODEL_NAME", "fixture")
	t.Setenv("CLOUD_MODEL_KEY", "synthetic")
	t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")
	f.user.call("PATCH", "settings", map[string]any{"inference": "cloud", "model": "fixture", "dailyCents": 2}, 200, nil)
	var local, cloud int
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "localhost:11434":
			switch r.URL.Path {
			case "/api/tags":
				return respond(200, `{"models":[{"name":"qwen3:4b"}]}`), nil
			case "/api/show":
				return respond(200, `{}`), nil
			case "/api/chat":
				local++
				return homeModelResponse(`{"use":"answer","text":"Local answer"}`), nil
			}
		case "cloud.example.test":
			cloud++
			return respond(200, `{"choices":[{"message":{"content":"{\"use\":\"answer\",\"text\":\"Cloud answer\"}"},"finish_reason":"stop"}],"usage":{"total_tokens":50}}`), nil
		}
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})
	in := homeInput{Message: "Where are we with the tide notes?", History: []homeExchange{{Question: "A synthetic private detail"}}}
	if reply := f.home(in); reply.Answer != "Local answer" || local != 1 || cloud != 0 {
		t.Fatalf("cloud policy leaked without per-turn consent: %+v", reply)
	}
	in.CloudConsent = true
	if reply := f.home(in); reply.Answer != "Cloud answer" || local != 1 || cloud != 1 {
		t.Fatalf("authorized cloud request did not use configured provider: %+v", reply)
	}
	if reply := f.home(in); !strings.Contains(reply.Answer, "budget") || local != 1 || cloud != 1 {
		t.Fatalf("budget failure routed somewhere else: %+v", reply)
	}
}

func TestHomeCalculatesExactly(t *testing.T) {
	if got, err := homeCalculate("add", "0.1", "0.2"); err != nil || got != "0.3" {
		t.Fatalf("decimal sum: %q %v", got, err)
	}
	if got, err := homeCalculate("divide", "1", "3"); err != nil || got != "1/3" {
		t.Fatalf("exact quotient: %q %v", got, err)
	}
	if _, err := homeCalculate("divide", "1", "0"); err == nil {
		t.Fatal("accepted division by zero")
	}
}

func TestHomeWithLocalOllama(t *testing.T) {
	base := os.Getenv("HOME_TEST_OLLAMA")
	if base == "" {
		t.Skip("HOME_TEST_OLLAMA is unset")
	}
	t.Setenv("OLLAMA_URL", base)
	f := newPersonalFixture(t)
	f.deferProviderSync()
	f.a.client.Timeout = 25 * time.Second
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), base+"/") {
			return http.DefaultTransport.RoundTrip(r)
		}
		return f.provider(r)
	})
	f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "timezone": "UTC"}, 200, nil)
	f.calendarTitle = "Tide calibration"
	reply := f.home(homeInput{Message: "Make a new Markdown document at work/tide-handoff.md containing exactly \"Tide sensor needs calibration.\" Then reserve a 25-minute calendar event with the exact title \"Tide calibration\" in the next free weekday slot."})
	if reply.Workflow == "" {
		t.Fatalf("local Home did not prepare the requested combination: %+v", reply)
	}
	p := f.load(fixtureWorkflow{ID: reply.Workflow}, "awaiting_approval", "approval", "approval")
	if p.Steps[0].Payload.File == nil || p.Steps[0].Payload.File.Path != "work/tide-handoff.md" ||
		strings.TrimSpace(p.Steps[0].Payload.Body) != "Tide sensor needs calibration." || p.Steps[1].Payload.Title != "Tide calibration" {
		t.Fatalf("wrong proposed changes: %+v", p.Steps)
	}
	from, err := time.Parse(time.RFC3339, p.Steps[1].Payload.Start)
	f.check(err)
	to, err := time.Parse(time.RFC3339, p.Steps[1].Payload.End)
	f.check(err)
	if to.Sub(from) != 25*time.Minute {
		t.Fatalf("wrong approved duration: %s", to.Sub(from))
	}
	f.approveHome(p)
	f.work()
	f.work()
	f.load(p, "completed", "verified", "verified")
	t.Logf("real local inference, synthetic providers: calls=%d tokens=%v planning_ms=%d", p.Calls, *p.Tokens, p.Planning)
}
