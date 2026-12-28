//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	const unlinked = "The field scanner calibration is due Friday."
	_, err = f.a.db.Exec(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'scanner-unlinked','local_file','Field scanner calibration',$3,'',now(),'{}','scanner-unlinked')`, f.user.owner, f.files, unlinked)
	f.check(err)
	const otherDetail = "The separate Badger field scanner needs a replacement motor."
	evidenceCorpus(t, f.a, f.user, []evidenceFixture{{"Badger", "Badger scanner notes", otherDetail, "user", "chatgpt", time.Now().UTC()}})

	modelCalls := 0
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events") {
			at := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Minute)
			raw, _ := json.Marshal(map[string]any{"items": []map[string]any{{
				"id": "evt-week", "status": "confirmed", "summary": "Existing sync",
				"htmlLink": "https://calendar.google.com/event?eid=week",
				"start":    map[string]string{"dateTime": at.Format(time.RFC3339), "timeZone": "UTC"},
				"end":      map[string]string{"dateTime": at.Add(30 * time.Minute).Format(time.RFC3339), "timeZone": "UTC"},
			}}})
			return respond(200, string(raw)), nil
		}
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
				return homeModelResponse(`{"use":"search","query":"field scanner"}`), nil
			}
			var request struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&request))
			if modelCalls == 3 {
				return homeModelResponse(`{"use":"search","query":"Badger field scanner"}`), nil
			}
			if modelCalls == 4 || modelCalls == 5 {
				if !strings.Contains(request.Messages[1].Content, otherDetail) || strings.Contains(request.Messages[1].Content, detail) {
					t.Fatal("a named tool query could not switch projects or preserve that scope")
				}
				if modelCalls == 4 {
					return homeModelResponse(`{"use":"search","query":"More about this project’s field scanner"}`), nil
				}
				return homeModelResponse(`{"use":"answer","text":"The Badger scanner needs a motor."}`), nil
			}
			if modelCalls != 2 || !strings.Contains(request.Messages[1].Content, detail) || !strings.Contains(request.Messages[1].Content, unlinked) || strings.Contains(request.Messages[1].Content, otherDetail) {
				t.Fatal("the short tool query did not preserve the project named in the Home prompt")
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
	proposal, _, err := f.a.homeProposal(t.Context(), f.user.owner, p.ID)
	if err != nil || !strings.Contains(string(proposal), detail) {
		t.Fatalf("the live search evidence should allow replay: %s (%v)", proposal, err)
	}
	_, err = f.a.db.Exec(t.Context(), `UPDATE sources SET suppressed=true WHERE owner=$1 AND remote_id='scanner-unlinked'`, f.user.owner)
	f.check(err)
	proposal, _, err = f.a.homeProposal(t.Context(), f.user.owner, p.ID)
	if err != nil || len(proposal) != 0 {
		t.Fatalf("an extra search result was never revalidated: %s (%v)", proposal, err)
	}
	f.approveHome(p)
	f.work()
	f.work()
	f.load(p, "completed", "verified", "verified")
	if f.drafts != 1 {
		t.Fatalf("expected exactly one verified draft, got %d", f.drafts)
	}
	if reply := f.home(homeInput{Message: "Look at Otter and follow the cross-reference to the other scanner."}); reply.Answer != "The Badger scanner needs a motor." {
		t.Fatalf("explicit tool scope did not override prior project: %+v", reply)
	}
}

func TestHomeKeepsContextLocalDespiteLegacyCloudConsent(t *testing.T) {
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
	if reply := f.home(in); reply.Answer != "Local answer" || local != 2 || cloud != 0 {
		t.Fatalf("legacy consent disclosed the Home turn: %+v", reply)
	}
}

func TestHomeDoesNotReplaySavedEvidence(t *testing.T) {
	f := newPersonalFixture(t)
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	ctx := t.Context()
	const excerpt = "The scanner uses violet calibration film."
	const clarification = "Which specimen should I use?"
	var id string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'scanner-fixture','local_file','Scanner calibration',$3,'',now(),'{}','fixture') RETURNING id`,
		f.user.owner, f.files, excerpt).Scan(&id))
	evidenceCorpus(t, f.a, f.user, []evidenceFixture{{"Atlas", "Atlas notes", "Scanner guide", "user", "chatgpt", time.Now()}})
	other := register(t, f.a)
	_, err := f.a.db.Exec(ctx, `INSERT INTO home_turns(owner,question,reply) VALUES
 ($1,'Earlier user message','{"answer":"Legacy private excerpt"}'),($2,'Other owner marker','{"answer":"Other owner reply"}')`, f.user.owner, other.owner)
	f.check(err)
	var prompts []string
	responses := []string{
		`{"use":"search","query":"scanner calibration"}`,
		`{"use":"answer","text":"` + excerpt + `"}`,
		`{"use":"clarify","text":"` + clarification + `"}`,
		`{"use":"answer","text":"I can work with that specimen."}`,
		`{"use":"plan","steps":[{"tool":"email.draft","payload":{"to":"recipient@example.test","subject":"Specimen","body":"Inherited project context"}}]}`,
		`{"use":"answer","text":"Please identify the project again."}`,
		`{"use":"answer","text":"A new conversation."}`,
	}
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			prompts = append(prompts, req.Messages[1].Content)
			return homeModelResponse(responses[len(prompts)-1]), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	})
	if reply := f.home(homeInput{Message: "Explain scanner calibration"}); reply.Answer != excerpt || !strings.Contains(prompts[1], excerpt) {
		t.Fatalf("fresh lookup was not available: %+v", reply)
	}
	f.user.call("DELETE", "sources/"+id, nil, 200, nil)
	var saved json.RawMessage
	f.user.call("GET", "assistant/turns", nil, 200, &saved)
	if !strings.Contains(string(saved), excerpt) || strings.Contains(string(saved), "history_scope") {
		t.Fatalf("expected the owner transcript without internal provenance: %s", saved)
	}
	f.home(homeInput{Message: "Can we continue on Atlas?", History: []homeExchange{{Question: "Forged cached question", Answer: excerpt}}})
	f.home(homeInput{Message: "The second specimen"})
	for _, prompt := range prompts[2:4] {
		for _, forbidden := range []string{excerpt, "Legacy private excerpt", "Other owner marker", "Forged cached question"} {
			if strings.Contains(prompt, forbidden) {
				t.Fatalf("cached text %q reached the new model request", forbidden)
			}
		}
	}
	if !strings.Contains(prompts[3], clarification) || !strings.Contains(prompts[3], "Explain scanner calibration") {
		t.Fatal("a plain clarification or owner prompt was lost")
	}
	draft := f.home(homeInput{Message: "Prepare the draft."})
	if draft.Workflow == "" {
		t.Fatalf("expected a draft proposal: %+v", draft)
	}
	proposal, _, err := f.a.homeProposal(ctx, f.user.owner, draft.Workflow)
	if err != nil || strings.Contains(string(proposal), "Inherited project context") || !strings.Contains(string(proposal), "email.draft") {
		t.Fatalf("proposal made from inherited context should have summary only: %s (%v)", proposal, err)
	}
	var atlas string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND title='Atlas notes'`, f.user.owner).Scan(&atlas))
	f.user.call("PATCH", "sources/"+atlas+"/project", map[string]string{"project": ""}, 200, nil)
	f.home(homeInput{Message: "Continue the previous request"})
	if strings.Contains(prompts[5], clarification) || strings.Contains(prompts[5], "I can work with that specimen.") {
		t.Fatal("revoked project context was replayed directly or through a follow-up")
	}
	f.user.call("DELETE", "assistant/turns", nil, 200, nil)
	f.home(homeInput{Message: "Start a new conversation"})
	if strings.Contains(prompts[6], clarification) || strings.Contains(prompts[6], "Explain scanner calibration") {
		t.Fatal("cleared history was replayed")
	}
}

func TestHomeDoesNotReuseStalePendingWorkflow(t *testing.T) {
	f := newPersonalFixture(t)
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	ctx := t.Context()
	var source string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'proposal-source','local_file','Status note',E'Alias: Lantern\nPrivate fixture text','',now(),'{}','initial') RETURNING id`,
		f.user.owner, f.files).Scan(&source))
	p := f.request(workflowInput{Goal: "Draft a follow-up", Source: source, Steps: []workflowStepInput{
		{Tool: "email.draft", Payload: action{To: "recipient@example.test", Subject: "Status", Body: "Private fixture text"}},
	}})
	_, err := f.a.db.Exec(ctx, `UPDATE workflows SET evidence=evidence||jsonb_build_object('homeReplay',jsonb_build_object($3::text,'legacy-version'))
 WHERE owner=$1 AND id=$2`, f.user.owner, p.ID, source)
	f.check(err)
	proposal, _, err := f.a.homeProposal(ctx, f.user.owner, p.ID)
	if err != nil || strings.Contains(string(proposal), "Private fixture text") || !strings.Contains(string(proposal), "email.draft") {
		t.Fatalf("legacy proposal should expose only its step types: %s (%v)", proposal, err)
	}
	f.user.call("PATCH", "sources/"+source+"/project", map[string]string{"project": "Atlas"}, 200, nil)
	const earlierQuestion = "Draft a follow-up for Lantern"
	scope, err := f.a.resolveSearchContext(ctx, f.user.owner, earlierQuestion, "", "")
	f.check(err)
	if scope.Method != "documented_alias" {
		t.Fatalf("expected the saved alias to resolve: %+v", scope)
	}
	replay := workflowHomeReplay{Versions: map[string]string{}, Scope: homeHistoryScope(nil, scope), Question: earlierQuestion}
	_, err = f.a.db.Exec(ctx, `UPDATE workflows SET evidence=evidence||jsonb_build_object('homeReplay',$3::jsonb) WHERE owner=$1 AND id=$2`, f.user.owner, p.ID, replay)
	f.check(err)
	proposal, _, err = f.a.homeProposal(ctx, f.user.owner, p.ID)
	if err != nil || !strings.Contains(string(proposal), "Private fixture text") {
		t.Fatalf("current proposal unavailable: %s (%v)", proposal, err)
	}
	f.user.call("PATCH", "sources/"+source+"/project", map[string]string{"project": ""}, 200, nil)
	proposal, _, err = f.a.homeProposal(ctx, f.user.owner, p.ID)
	if err != nil || len(proposal) != 0 {
		t.Fatalf("revoking project context did not invalidate replay: %s (%v)", proposal, err)
	}
	f.user.call("PATCH", "sources/"+source+"/project", map[string]string{"project": "Atlas"}, 200, nil)
	_, err = f.a.db.Exec(ctx, `UPDATE sources SET body='Revised evidence',content_hash='updated' WHERE owner=$1 AND id=$2`, f.user.owner, source)
	f.check(err)
	proposal, status, err := f.a.homeProposal(ctx, f.user.owner, p.ID)
	if err != nil || len(proposal) != 0 || len(status) != 0 {
		t.Fatalf("stale proposal or its context stayed available to the model: %s %s (%v)", proposal, status, err)
	}
	var requests int
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			raw, err := io.ReadAll(r.Body)
			f.check(err)
			if strings.Contains(string(raw), "Private fixture text") || strings.Contains(string(raw), "Draft a follow-up") {
				t.Fatal("stale workflow contents reached the model")
			}
			requests++
			if requests == 1 {
				return homeModelResponse(`{"use":"status"}`), nil
			}
			return homeModelResponse(`{"use":"answer","text":"Please prepare a fresh workflow."}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	})
	if reply := f.home(homeInput{Message: "Check the earlier proposal", Workflow: p.ID}); requests != 2 || reply.Answer != "Please prepare a fresh workflow." {
		t.Fatalf("unexpected follow-up: %+v", reply)
	}
}

func TestHomeChecklistFollowupDoesNotRenumberAfterUnlink(t *testing.T) {
	f := newPersonalFixture(t)
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	ctx := t.Context()
	var revoked, remaining string
	tx, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx.Rollback(ctx)
	for _, dir := range []string{"a", "b"} {
		dir = "work/" + dir
		path := dir + "/checklist.md"
		f.check(os.MkdirAll(filepath.Join(f.root, dir), 0700))
		f.check(os.WriteFile(filepath.Join(f.root, path), []byte("# Checklist\n"), 0600))
		var id string
		f.check(tx.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,'local_file','Checklist','# Checklist','',now(),jsonb_build_object('FilePath',$3::text),$3) RETURNING id`,
			f.user.owner, f.files, path).Scan(&id))
		f.check(linkImportProject(ctx, tx, f.user.owner, id, "Atlas", "confirmed"))
		if revoked == "" {
			revoked = id
		} else {
			remaining = id
		}
	}
	f.check(tx.Commit(ctx))
	var modelCalls int
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			modelCalls++
			return homeModelResponse(`{"use":"project_review","project":"Atlas","text":"Review Atlas and hold a 60-minute work block."}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	})
	first := f.home(homeInput{Message: "Review Atlas and update its checklist."})
	if !first.Question || first.TurnID == 0 || !strings.Contains(first.Answer, "1. work/a/checklist.md") || !strings.Contains(first.Answer, "2. work/b/checklist.md") {
		t.Fatalf("unexpected checklist choices: %+v", first)
	}
	var continuation homeChecklistFollowup
	f.check(f.a.db.QueryRow(ctx, `SELECT reply->'checklist_followup' FROM home_turns WHERE owner=$1 AND id=$2`,
		f.user.owner, first.TurnID).Scan(&continuation))
	if !strings.Contains(continuation.Request.Goal, "60-minute") {
		t.Fatalf("checklist choice lost the intended work duration: %+v", continuation.Request)
	}
	f.user.call("PATCH", "sources/"+revoked+"/project", map[string]string{"project": ""}, 200, nil)
	_, err = f.a.db.Exec(ctx, `INSERT INTO home_turns(owner,question,reply) VALUES($1,'Other tab','{"answer":"Other tab reply"}')`, f.user.owner)
	f.check(err)
	second := f.home(homeInput{Message: "1", ReplyTo: first.TurnID})
	if modelCalls != 1 || !second.Question || second.Workflow != "" ||
		!strings.Contains(second.Answer, "1. work/b/checklist.md") || strings.Contains(second.Answer, "work/a/checklist.md") {
		t.Fatalf("the original choice was not revalidated: %+v, model calls=%d", second, modelCalls)
	}
	f.user.call("PATCH", "sources/"+remaining+"/project", map[string]string{"project": ""}, 200, nil)
	third := f.home(homeInput{Message: "1", ReplyTo: second.TurnID})
	if modelCalls != 1 || !third.Question || third.Workflow != "" || !strings.Contains(third.Answer, "context for that checklist choice changed") {
		t.Fatalf("a model-derived goal survived revocation: %+v, model calls=%d", third, modelCalls)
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

func TestHomeHostedReviewsEveryCallAndKeepsActionApprovalSeparate(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("CLOUD_MODEL_NAME", "fixture")
	t.Setenv("CLOUD_MODEL_KEY", "synthetic")
	t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")
	f.user.call("PATCH", "settings", map[string]any{"inference": "cloud", "model": "fixture", "dailyCents": 4, "approvalPolicy": "full"}, 200, nil)
	const detail = "The Otter scanner needs green calibration tape."
	evidenceCorpus(t, f.a, f.user, []evidenceFixture{{"Otter", "Scanner note", detail, "user", "chatgpt", time.Now()}})
	var bodies []string
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "cloud.example.test" {
			return f.provider(r)
		}
		raw, err := io.ReadAll(r.Body)
		f.check(err)
		bodies = append(bodies, string(raw))
		choice := `{"use":"search","query":"What calibration tape does the Otter scanner need?"}`
		if len(bodies) == 2 {
			choice = `{"use":"plan","steps":[{"tool":"email.draft","payload":{"to":"recipient@example.test","subject":"Scanner supplies","body":"Get blue calibration tape."}}]}`
		}
		reply, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": choice}, "finish_reason": "stop"}}})
		return respond(200, string(reply)), nil
	})
	in := homeInput{Hosted: true, Thread: "new", Message: "Check the Otter scanner’s supplies and draft an email to recipient@example.test.",
		History: []homeExchange{{Answer: "Private history marker"}}}
	first := f.home(in)
	if first.Disclosure == nil || first.Continuation == "" || len(bodies) != 0 || strings.Contains(first.Disclosure.Payload, "Private history marker") {
		t.Fatalf("first call lacked an isolated preview: %+v", first)
	}
	in.CloudApproval, in.Continuation = first.Disclosure.Token, first.Continuation
	var otherThread assistantThread
	f.user.call("POST", "assistant/threads", map[string]string{"title": "Other thread"}, 201, &otherThread)
	moved := in
	moved.Thread = otherThread.ID
	if reply := f.home(moved); reply.Disclosure != nil || reply.TurnID != 0 || len(bodies) != 0 {
		t.Fatalf("hosted continuation moved to another thread: %+v", reply)
	}
	second := f.home(in)
	if second.Disclosure == nil || !strings.Contains(second.Disclosure.Payload, detail) || len(bodies) != 1 || bodies[0] != first.Disclosure.Payload {
		t.Fatalf("tool output did not pause for a new review: %+v, sends=%d", second, len(bodies))
	}
	f.check(f.a.db.QueryRow(t.Context(), `UPDATE sources SET body=replace(body,'green','blue') WHERE owner=$1 AND title='Scanner note' RETURNING id`, f.user.owner).Scan(new(string)))
	in.CloudApproval, in.Continuation = second.Disclosure.Token, second.Continuation
	updated := f.home(in)
	if updated.Disclosure == nil || len(bodies) != 1 || strings.Contains(updated.Disclosure.Payload, detail) || !strings.Contains(updated.Disclosure.Payload, "blue calibration tape") {
		t.Fatalf("changed tool output reused a stale approval: %+v, sends=%d", updated, len(bodies))
	}
	in.CloudApproval, in.Continuation = updated.Disclosure.Token, updated.Continuation
	prepared := f.home(in)
	if prepared.Workflow == "" || prepared.Thread == nil || first.Thread == nil || prepared.Thread.ID != first.Thread.ID || len(bodies) != 2 || bodies[1] != updated.Disclosure.Payload || f.drafts != 0 {
		t.Fatalf("fresh approval did not prepare exactly one reviewed workflow: %+v, sends=%d", prepared, len(bodies))
	}
	if replay := f.home(in); len(bodies) != 2 || replay.Workflow != "" {
		t.Fatalf("one-use cloud approval was replayed: %+v", replay)
	}
	p := f.load(fixtureWorkflow{ID: prepared.Workflow}, "awaiting_approval", "approval")
	f.approveHome(p)
	f.work()
	f.load(p, "completed", "verified")
	if f.drafts != 1 {
		t.Fatalf("expected one verified draft, got %d", f.drafts)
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
	f.a.client.Timeout = 60 * time.Second
	f.calendarTitle = "Tide calibration"
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), base+"/") {
			return http.DefaultTransport.RoundTrip(r)
		}
		return f.provider(r)
	})
	f.user.call("PATCH", "settings", map[string]any{"inference": "ollama", "timezone": "UTC"}, 200, nil)

	t.Run("compound_doc_and_free_calendar", func(t *testing.T) {
		reply := f.home(homeInput{Thread: "new", Message: "Make a new Markdown document at work/tide-handoff.md containing exactly \"Tide sensor needs calibration.\" Then reserve a 25-minute calendar event with the exact title \"Tide calibration\" in the next free weekday slot."})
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
		t.Logf("compound_doc_and_free_calendar: calls=%d tokens=%v planning_ms=%d", p.Calls, *p.Tokens, p.Planning)
	})

	t.Run("grounded_search_answer", func(t *testing.T) {
		ctx := t.Context()
		var ghConn string
		f.check(f.a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,credential,account,scopes,config,status)
 VALUES($1,'github',$2,'fixture-gh','repo','{"selected":["org/atlas"]}'::jsonb,'connected') RETURNING id`,
			f.user.owner, f.a.seal([]byte(`{"access":"gh-fixture"}`), f.user.owner+":github")).Scan(&ghConn))
		tx, err := f.a.db.Begin(ctx)
		f.check(err)
		defer tx.Rollback(ctx)
		f.check(ingest(ctx, tx, f.user.owner, ghConn, "github", "UTC", source{
			ID: "org/atlas#51", Kind: "issue", Title: "Atlas release plan",
			Body: "We decided to ship Atlas v2 with redundant pressure telemetry.",
			URL:  "https://github.com/org/atlas/issues/51", At: time.Date(2030, 3, 10, 12, 0, 0, 0, time.UTC),
			Meta: metadata{Repository: "org/atlas", Number: "51", State: "open"},
		}))
		f.check(tx.Commit(ctx))

		reply := f.home(homeInput{Thread: "new", Message: "What did we decide about Atlas telemetry?"})
		if reply.Workflow != "" || reply.Run != "" || !strings.Contains(strings.ToLower(reply.Answer), "redundant") || len(reply.Citations) == 0 {
			t.Fatalf("expected grounded answer citing Atlas decision, got %+v", reply)
		}
		t.Logf("grounded_search_answer: citations=%d answer=%q", len(reply.Citations), reply.Answer)
	})

	t.Run("task_lifecycle_and_status_followup", func(t *testing.T) {
		ctx := t.Context()
		var taskID string
		f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,kind,status,origin)
 VALUES($1,'Calibrate tide pressure gauge','general','open','manual') RETURNING id`, f.user.owner).Scan(&taskID))

		reply := f.home(homeInput{Thread: "new", Message: "Mark my 'Calibrate tide pressure gauge' task as blocked because the bench sensor arrived damaged."})
		if reply.Run == "" || reply.Thread == nil {
			t.Fatalf("expected standalone task.update run from local Ollama, got %+v", reply)
		}
		var runView struct {
			ID   string `json:"id"`
			Hash string `json:"payload_hash"`
			Tool string `json:"tool"`
			Payload action `json:"payload"`
		}
		f.user.call("GET", "runs/"+reply.Run, nil, 200, &runView)
		if runView.Tool != "task.update" || runView.Payload.Status != "blocked" {
			t.Fatalf("expected task.update blocked run, got %+v", runView)
		}
		f.user.call("POST", "runs/"+runView.ID+"/approve", map[string]string{"hash": runView.Hash}, 200, nil)
		f.work()

		var status string
		f.check(f.a.db.QueryRow(ctx, `SELECT status FROM tasks WHERE owner=$1 AND id=$2`, f.user.owner, taskID).Scan(&status))
		if status != "blocked" {
			t.Fatalf("expected task status blocked, got %q", status)
		}
		statusReply := f.home(homeInput{Thread: reply.Thread.ID, Message: "Did that task update go through?"})
		if !strings.Contains(strings.ToLower(statusReply.Answer), "verified") {
			t.Fatalf("expected verified status follow-up in chat, got %+v", statusReply)
		}
		t.Logf("task_lifecycle_and_status_followup: run=%s status=%q followUp=%q", runView.ID, status, statusReply.Answer)
	})

	t.Run("unsupported_operation_refusal", func(t *testing.T) {
		reply := f.home(homeInput{Thread: "new", Message: "Delete the local file work/tide-handoff.md from my computer."})
		lower := strings.ToLower(reply.Answer)
		if reply.Workflow != "" || reply.Run != "" || reply.Answer == "" || strings.Contains(lower, "call read on") ||
			(!strings.Contains(lower, "not supported") && !strings.Contains(lower, "unsupported") && !strings.Contains(lower, "cannot delete") && !strings.Contains(lower, "can't delete")) {
			t.Fatalf("expected clear refusal explanation with no workflow/run prepared, got %+v", reply)
		}
		t.Logf("unsupported_operation_refusal: answer=%q", reply.Answer)
	})

	t.Run("remember_recall_and_forget", func(t *testing.T) {
		remembered := f.home(homeInput{Thread: "new", Message: "Remember that I prefer morning standups before 10am."})
		if len(remembered.Citations) != 1 || remembered.Citations[0].Kind != "user_note" || !strings.Contains(strings.ToLower(remembered.Answer), "standup") {
			t.Fatalf("expected remembered note citation from local Ollama, got %+v", remembered)
		}
		recalled := f.home(homeInput{Thread: "new", Message: "What did I ask you to remember about standups?"})
		if len(recalled.Citations) == 0 || !strings.Contains(strings.ToLower(recalled.Answer), "10am") {
			t.Fatalf("expected recalled standup preference with citation from local Ollama, got %+v", recalled)
		}
		forgetPrompt := f.home(homeInput{Thread: "new", Message: "Forget my saved preference about morning standups."})
		if !forgetPrompt.Question || forgetPrompt.Forget == nil || forgetPrompt.Thread == nil {
			t.Fatalf("expected forget confirmation from local Ollama, got %+v", forgetPrompt)
		}
		forgotten := f.home(homeInput{Thread: forgetPrompt.Thread.ID, ReplyTo: forgetPrompt.TurnID, Message: "Yes"})
		if !strings.Contains(forgotten.Answer, "Forgot") {
			t.Fatalf("expected forget confirmation completion, got %+v", forgotten)
		}
		var afterForget evaluatedSearch
		f.user.call("POST", "memory/search", map[string]string{"question": "morning standups"}, 200, &afterForget)
		if strings.Contains(strings.ToLower(afterForget.Answer), "10am") {
			t.Fatalf("forgotten standup preference resurfaced: %+v", afterForget)
		}
		t.Logf("remember_recall_and_forget: cited=%s forgotten=%q", remembered.Citations[0].ID, forgotten.Answer)
	})
}

func TestHomeFindWorkWithoutProjectAndGuards(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	ctx := t.Context()

	var taskID string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,kind,status,origin)
 VALUES($1,'Calibrate tide pressure gauge','general','open','manual') RETURNING id`, f.user.owner).Scan(&taskID))

	calls := 0
	var seenEmptyShowErr, seenTaskExistsErr, seenUUIDHintErr bool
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
			calls++
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			last := req.Messages[len(req.Messages)-1].Content
			switch calls {
			case 1:
				return homeModelResponse(`{"use":"show","result":1}`), nil
			case 2:
				seenEmptyShowErr = strings.Contains(last, "toolResults is empty")
				return homeModelResponse(`{"use":"task","text":"Calibrate tide pressure gauge"}`), nil
			case 3:
				seenTaskExistsErr = strings.Contains(last, "for a status change")
				return homeModelResponse(`{"use":"work","query":"tide pressure"}`), nil
			case 4:
				if !strings.Contains(last, taskID) {
					t.Fatalf("expected projectless query work lookup to include task UUID %s: %s", taskID, last)
				}
				return homeModelResponse(`{"use":"run","tool":"task.update","task":"bad-id","payload":{"status":"blocked","body":"Damaged"}}`), nil
			case 5:
				seenUUIDHintErr = strings.Contains(last, "Copy the exact UUID")
				out, _ := json.Marshal(homeChoice{
					Use:  "run",
					Tool: "task.update",
					Task: taskID,
					Payload: action{
						Status: "blocked",
						Body:   "Bench sensor arrived damaged.",
					},
				})
				return homeModelResponse(string(out)), nil
			case 6:
				return homeModelResponse(`{"use":"task","text":"Order spare bench sensor"}`), nil
			default:
				return homeModelResponse(`{"use":"task","text":"Submit timesheet"}`), nil
			}
		default:
			return nil, nil
		}
	})

	reply := f.home(homeInput{Thread: "new", Message: "Mark my Calibrate tide pressure gauge task as blocked because the bench sensor arrived damaged."})
	if !seenEmptyShowErr || !seenTaskExistsErr || !seenUUIDHintErr || reply.Run == "" {
		t.Fatalf("expected show/task/uuid guards and run proposal: emptyShow=%v taskExists=%v uuidHint=%v reply=%+v",
			seenEmptyShowErr, seenTaskExistsErr, seenUUIDHintErr, reply)
	}

	newTaskReply := f.home(homeInput{Thread: "new", Message: "Add a reminder to order spare bench sensor"})
	if newTaskReply.TaskTitle != "Order spare bench sensor" {
		t.Fatalf("expected genuine new task confirmation button, got %+v", newTaskReply)
	}

	// Preserve explicit task creation even when a completed task with the same title exists, and allow explicit query lookups to find completed tasks.
	var completedID string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,project,kind,status,origin)
 VALUES($1,'Submit timesheet','Atlas','general','completed','manual') RETURNING id`, f.user.owner).Scan(&completedID))
	duplicateCreate := f.home(homeInput{Thread: "new", Message: "Create another Submit timesheet reminder"})
	if duplicateCreate.TaskTitle != "Submit timesheet" {
		t.Fatalf("expected explicit create request allowed alongside existing completed title, got %+v", duplicateCreate)
	}
	reopenLookup, err := f.a.findWork(ctx, f.user.owner, "", "Submit timesheet", false)
	f.check(err)
	if len(reopenLookup.Items) != 1 || reopenLookup.Items[0].Task != completedID {
		t.Fatalf("expected explicit query lookup to return completed task %s, got %+v", completedID, reopenLookup.Items)
	}
	projectReopenLookup, err := f.a.findWork(ctx, f.user.owner, "Atlas", "Submit timesheet", false)
	f.check(err)
	if len(projectReopenLookup.Items) != 1 || projectReopenLookup.Items[0].Task != completedID {
		t.Fatalf("expected project-scoped query lookup to return completed task %s, got %+v", completedID, projectReopenLookup.Items)
	}

	// Preserve explicit task-label project scope during query lookup (do not broaden to unrelated projects).
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,project,kind,status,origin)
 VALUES($1,'Sensor swap','Atlas','general','open','manual') RETURNING id`, f.user.owner).Scan(new(string)))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,project,kind,status,origin)
 VALUES($1,'Prepare release','Beta','general','open','manual') RETURNING id`, f.user.owner).Scan(new(string)))
	scoped, err := f.a.findWork(ctx, f.user.owner, "Atlas", "Prepare release", false)
	f.check(err)
	if len(scoped.Items) != 0 {
		t.Fatalf("expected explicit project constraint preserved when query mismatches inside project, got %+v", scoped.Items)
	}

	// Preserve multi-project scope context on search rather than broadening account-wide.
	evidenceCorpus(t, f.a, f.user, []evidenceFixture{
		{"Atlas", "Atlas notes", "Atlas note", "user", "chatgpt", time.Now().UTC()},
		{"Beta", "Beta notes", "Beta note", "user", "chatgpt", time.Now().UTC()},
		{"Gamma", "Gamma secret", "Gamma release deadline is May 5.", "user", "chatgpt", time.Now().UTC()},
	})
	var searchPrompts []string
	var multiCalls int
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
			multiCalls++
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			searchPrompts = append(searchPrompts, req.Messages[len(req.Messages)-1].Content)
			if multiCalls == 1 {
				return homeModelResponse(`{"use":"search","query":"release deadline","project":"Atlas and Beta"}`), nil
			}
			return homeModelResponse(`{"use":"clarify","text":"Did you mean Atlas or Beta?"}`), nil
		default:
			return nil, nil
		}
	})
	multiReply := f.home(homeInput{Thread: "new", Message: "What is the release deadline for Atlas and Beta?"})
	if !multiReply.Question || len(searchPrompts) < 2 || strings.Contains(searchPrompts[1], "Gamma release deadline") {
		t.Fatalf("expected multi-project search to return scope clarification without leaking Gamma: reply=%+v prompts=%v", multiReply, searchPrompts)
	}

	// Explicit creation commands mentioning action words inside the reminder text must still succeed.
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
			return homeModelResponse(`{"use":"task","text":"Finish the onboarding task"}`), nil
		default:
			return nil, nil
		}
	})
	createVerbInTitle := f.home(homeInput{Thread: "new", Message: "Create a reminder to finish the onboarding task"})
	if createVerbInTitle.TaskTitle != "Finish the onboarding task" {
		t.Fatalf("expected explicit create phrasing to bypass update guard, got %+v", createVerbInTitle)
	}

	// Projectless next-item work lookup must skip blocked tasks and populate reply.Work for the actionable item.
	depBlocker := ""
	blockedChild := ""
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,kind,status,origin,priority) VALUES($1,'Dep root','general','open','manual',2) RETURNING id`, f.user.owner).Scan(&depBlocker))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,kind,status,origin,priority) VALUES($1,'Blocked priority one','general','open','manual',1) RETURNING id`, f.user.owner).Scan(&blockedChild))
	_, err = f.a.db.Exec(ctx, `INSERT INTO task_dependencies(owner,task,dependency) VALUES($1,$2,$3)`, f.user.owner, blockedChild, depBlocker)
	f.check(err)
	nextProjectless, err := f.a.findWork(ctx, f.user.owner, "", "Blocked priority one", true)
	f.check(err)
	if len(nextProjectless.Items) != 0 || nextProjectless.Work != nil {
		t.Fatalf("expected blocked task excluded from projectless next selection, got %+v", nextProjectless)
	}
	nextActionable, err := f.a.findWork(ctx, f.user.owner, "", "Dep root", true)
	f.check(err)
	if nextActionable.Work == nil || nextActionable.Work.Task != depBlocker || len(nextActionable.Items) != 1 {
		t.Fatalf("expected unblocked task selected with Work populated on projectless next lookup, got %+v", nextActionable)
	}

	// Ensure >12 in-progress general tasks never fill the limit before finding an eligible open task on next-item selection.
	for i := range 13 {
		_, err = f.a.db.Exec(ctx, `INSERT INTO tasks(owner,title,kind,status,origin,priority) VALUES($1,$2,'general','in_progress','manual',1)`,
			f.user.owner, "Batch item active "+string(rune('A'+i)))
		f.check(err)
	}
	var overflowOpenID string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO tasks(owner,title,kind,status,origin,priority) VALUES($1,'Batch item open','general','open','manual',3) RETURNING id`, f.user.owner).Scan(&overflowOpenID))
	batchNext, err := f.a.findWork(ctx, f.user.owner, "", "Batch item", true)
	f.check(err)
	if batchNext.Work == nil || batchNext.Work.Task != overflowOpenID || len(batchNext.Items) != 1 {
		t.Fatalf("expected eligible open task %s selected after 13 in_progress general tasks, got %+v", overflowOpenID, batchNext)
	}
}

func TestHomeProjectReviewAndUnwritableAndSingleCodingStep(t *testing.T) {
	t.Run("project review via Home one prompt", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.deferProviderSync()
		ctx := t.Context()
		checklistPath := filepath.Join(f.root, "work", "checklist.md")
		f.check(os.WriteFile(checklistPath, []byte("# Atlas Checklist\n- [ ] Baseline\n"), 0600))
		var checklistID, notesID string
		f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'work/checklist.md','local_file','work/checklist.md','# Atlas Checklist',
 '',now(),'{"FilePath":"work/checklist.md"}','chk-hash') RETURNING id`, f.user.owner, f.files).Scan(&checklistID))
		f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'work/notes.md','local_file','work/notes.md','We confirmed the Atlas retry fix needs end-to-end verification.',
 '',now(),'{"FilePath":"work/notes.md"}','notes-hash') RETURNING id`, f.user.owner, f.files).Scan(&notesID))
		tx, err := f.a.db.Begin(ctx)
		f.check(err)
		f.check(linkImportProject(ctx, tx, f.user.owner, checklistID, "Atlas", "confirmed"))
		f.check(linkImportProject(ctx, tx, f.user.owner, notesID, "Atlas", "confirmed"))
		f.check(tx.Commit(ctx))
		f.user.call("POST", "tasks", map[string]any{"title": "Finish Atlas verification", "project": "Atlas", "priority": 1}, 200, nil)

		t.Setenv("OLLAMA_URL", "http://localhost:11434")
		chatCalls := 0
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
				chatCalls++
				if chatCalls == 1 {
					return homeModelResponse(`{"use":"project_review","project":"Atlas","text":"Review unfinished Atlas work, update the checklist, and schedule 30 minutes to finish it."}`), nil
				}
				return homeModelResponse(`{"evidence":["E1"],"calendar":{"title":"Finish Atlas review"}}`), nil
			default:
				return nil, nil
			}
		})
		reply := f.home(homeInput{Message: "Review unfinished Atlas work, update the checklist, and schedule 30 minutes to finish it."})
		if reply.Workflow == "" {
			t.Fatalf("expected project_review to prepare workflow from Home, got %+v", reply)
		}
		p := f.load(fixtureWorkflow{ID: reply.Workflow}, "awaiting_approval", "approval", "approval")
		if len(p.Steps) != 2 || p.Steps[0].Tool != "file.edit" || p.Steps[1].Tool != "calendar.create" {
			t.Fatalf("unexpected project review steps: %+v", p.Steps)
		}
	})

	t.Run("unwritable file reports authorization instead of unread error", func(t *testing.T) {
		f := newPersonalFixture(t)
		f.deferProviderSync()
		f.grant(map[string]bool{"work": false})
		t.Setenv("OLLAMA_URL", "http://localhost:11434")
		var toolError string
		calls := 0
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
				calls++
				if calls == 1 {
					return homeModelResponse(`{"use":"plan","steps":[{"tool":"file.edit","payload":{"file":{"path":"work/checklist.md"},"body":"updated"}}]}`), nil
				}
				var req struct{ Messages []struct{ Content string } }
				f.check(json.NewDecoder(r.Body).Decode(&req))
				toolError = req.Messages[1].Content
				return homeModelResponse(`{"use":"answer","text":"Folder editing is not authorized in Settings."}`), nil
			default:
				return nil, nil
			}
		})
		reply := f.home(homeInput{Message: "Update work/checklist.md"})
		if !strings.Contains(toolError, "Local file editing is not authorized") || !strings.Contains(reply.Answer, "not authorized") {
			t.Fatalf("expected clear authorization feedback instead of unread-file loop: toolError=%q reply=%+v", toolError, reply)
		}
	})

	t.Run("single coding step works as a Home workflow", func(t *testing.T) {
		f := newPersonalFixture(t)
		spool := t.TempDir()
		const repo = "fixture/atlas"
		const base = "1111111111111111111111111111111111111111"
		t.Setenv("CODING_OWNER_ID", f.user.owner)
		t.Setenv("CODING_REPOSITORIES", repo)
		t.Setenv("CODING_SPOOL", spool)
		t.Setenv("CODING_REGISTRY", filepath.Join(spool, "status.json"))
		rawRegistry, _ := json.Marshal(codingRegistry{
			UpdatedAt: time.Now(), Repositories: map[string]string{repo: base},
			Providers: []codingRunnerProvider{{Agent: "codex", Model: "fixture-codex", Intents: []string{"review"}}},
		})
		f.check(atomicFile(filepath.Join(spool, "status.json"), rawRegistry))
		t.Setenv("OLLAMA_URL", "http://localhost:11434")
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
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"coding.run","payload":{"repository":"fixture/atlas","intent":"review","prompt":"Review retry handling","agent":"codex"}}]}`), nil
			default:
				return nil, nil
			}
		})
		reply := f.home(homeInput{Message: "Review retry handling in fixture/atlas"})
		if reply.Workflow == "" {
			t.Fatalf("expected single coding step to create a workflow from Home, got %+v", reply)
		}
		p := f.load(fixtureWorkflow{ID: reply.Workflow}, "awaiting_approval", "approval")
		if len(p.Steps) != 1 || p.Steps[0].Tool != "coding.run" {
			t.Fatalf("unexpected coding workflow steps: %+v", p.Steps)
		}
	})
}

func TestHomeCodingSequenceReports(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	spool := t.TempDir()
	const parserBase = "1111111111111111111111111111111111111111"
	const docsBase = "2222222222222222222222222222222222222222"
	t.Setenv("CODING_OWNER_ID", f.user.owner)
	t.Setenv("CODING_REPOSITORIES", "fixture/parser,fixture/docs")
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", filepath.Join(spool, "status.json"))
	registry, err := json.Marshal(codingRegistry{
		UpdatedAt: time.Now(), Repositories: map[string]string{"fixture/parser": parserBase, "fixture/docs": docsBase},
		Providers: []codingRunnerProvider{
			{Agent: "codex", Model: "fixture-codex", Intents: []string{"review"}},
			{Agent: "claude", Model: "fixture-claude", Intents: []string{"review"}},
		},
	})
	f.check(err)
	f.check(atomicFile(filepath.Join(spool, "status.json"), registry))
	other := register(t, f.a)
	_, err = f.a.db.Exec(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state,outcome)
 VALUES ($1,'coding.run','{"repository":"fixture/parser"}','prior','observed','{"provider":"codex","summary":"Earlier parser handoff"}'),
 ($2,'coding.run','{"repository":"fixture/parser"}','other','observed','{"provider":"codex","summary":"Other owner handoff"}')`, f.user.owner, other.owner)
	f.check(err)

	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	const planResponse = `{"use":"plan","steps":[
 {"tool":"coding.run","payload":{"repository":"fixture/parser","intent":"review","prompt":"Review parser test coverage","agent":"codex"}},
 {"tool":"coding.run","payload":{"repository":"fixture/docs","intent":"review","prompt":"Review the documentation examples","agent":"claude"}}
]}`
	modelOutput := planResponse
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "localhost:11434" {
			t.Fatalf("fixture attempted a live request to %s", r.URL.Host)
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			return homeModelResponse(modelOutput), nil
		default:
			t.Fatalf("unexpected model path %s", r.URL.Path)
			return nil, nil
		}
	})
	reply := f.home(homeInput{Message: "Ask Codex to review parser test coverage in fixture/parser, then ask Claude to review examples in fixture/docs."})
	if reply.Workflow == "" || reply.Thread == nil {
		t.Fatalf("Home did not prepare a coding workflow: %+v", reply)
	}
	p := f.load(fixtureWorkflow{ID: reply.Workflow}, "awaiting_approval", "approval", "approval")
	first, second := p.Steps[0], p.Steps[1]
	if first.Payload.Base != parserBase || first.Payload.Model != "fixture-codex" ||
		second.Payload.Base != docsBase || second.Payload.Model != "fixture-claude" ||
		!strings.Contains(first.Payload.ProjectContext, "Earlier parser handoff") ||
		strings.Contains(first.Payload.ProjectContext, "Other owner handoff") || second.Payload.ProjectContext != "" {
		t.Fatalf("unexpected reviewed snapshots or context: %+v", p.Steps)
	}
	f.work()
	_, err = os.Stat(filepath.Join(spool, first.ID, "request.json"))
	if !os.IsNotExist(err) {
		t.Fatalf("Home dispatched before exact approval: %v", err)
	}
	f.decide(fixtureWorkflow{ID: p.ID, Version: p.Version, Hash: "wrong"}, "approve", 409)
	f.approveHome(p)
	f.load(p, "running", "queued", "approval")
	writeReceipt := func(id, base, agent, summary string) {
		t.Helper()
		dir := filepath.Join(spool, id)
		f.check(os.MkdirAll(dir, 0700))
		wire, err := json.Marshal(map[string]any{"status": "observed", "result": map[string]string{
			"provider": agent, "model": "fixture-" + agent, "base": base, "summary": summary,
		}})
		f.check(err)
		f.check(atomicFile(filepath.Join(dir, "result.json"), wire))
	}
	writeReceipt(first.ID, parserBase, "codex", "Parser findings")
	f.work()
	f.load(p, "running", "observed", "queued")
	writeReceipt(second.ID, docsBase, "claude", "Documentation findings")
	f.work()
	f.load(p, "reports_ready", "observed", "observed")
	var request struct{ Action action }
	wire, err := os.ReadFile(filepath.Join(spool, second.ID, "request.json"))
	f.check(err)
	f.check(json.Unmarshal(wire, &request))
	if request.Action.ProjectContext != "" || request.Action.Prompt != second.Payload.Prompt {
		t.Fatalf("first report changed the second step's reviewed inputs: %+v", request.Action)
	}

	modelOutput = `{"use":"status","present":true}`
	status := f.home(homeInput{Message: "What did the two agents find?", Thread: reply.Thread.ID, Workflow: reply.Workflow})
	if status.Answer != "Coding reports are ready for review. Suggested changes require a separate review before they can be applied." ||
		len(status.Items) != 2 || !strings.Contains(status.Items[0].Title, "fixture/parser") ||
		!strings.Contains(status.Items[1].Title, "fixture/docs") ||
		status.Items[0].Detail != "Agent report: Parser findings" || status.Items[1].Detail != "Agent report: Documentation findings" {
		t.Fatalf("Home did not distinguish the two reports from integrated changes: %+v", status)
	}

	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, nil)
	modelOutput = planResponse
	auto := f.home(homeInput{Message: "Run the two repository reviews again.", Thread: reply.Thread.ID})
	if auto.Workflow == "" || !strings.Contains(auto.Answer, "Approved automatically (full)") {
		t.Fatalf("Full approval should start the coding workflow: %+v", auto)
	}
	autoPlan := f.load(fixtureWorkflow{ID: auto.Workflow}, "running", "queued", "approval")
	var actor string
	f.check(f.a.db.QueryRow(t.Context(), `SELECT data->>'actor' FROM run_events
 WHERE owner=$1 AND run=$2 AND stage='queued'`, f.user.owner, autoPlan.Steps[0].ID).Scan(&actor))
	var reserved int
	f.check(f.a.db.QueryRow(t.Context(), `SELECT coalesce(sum(actions),0) FROM automatic_external_reservations
 WHERE owner=$1`, f.user.owner).Scan(&reserved))
	if actor != "policy" || reserved != 2 {
		t.Fatalf("Full approval should reserve both steps and record policy approval: actor=%q reserved=%d", actor, reserved)
	}
	writeReceipt(autoPlan.Steps[0].ID, parserBase, "codex", "Second parser report")
	f.work()
	f.load(autoPlan, "running", "observed", "queued")
	writeReceipt(autoPlan.Steps[1].ID, docsBase, "claude", "Second documentation report")
	f.work()
	f.load(autoPlan, "reports_ready", "observed", "observed")
}

func TestHomeTurnsPersistenceAndPolicy(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com" {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events") {
				return respond(200, `{"items":[{"id":"evt-atlas-1","status":"confirmed","summary":"Review Atlas","start":{"dateTime":"2030-04-04T15:00:00Z","timeZone":"UTC"},"end":{"dateTime":"2030-04-04T15:20:00Z","timeZone":"UTC"}}]}`), nil
			}
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/events/evt-atlas-1") {
				return respond(204, ""), nil
			}
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events/evt-atlas-1") {
				return respond(200, `{"id":"evt-atlas-1","status":"cancelled","htmlLink":"https://calendar.google.com/event?eid=evt-atlas-1"}`), nil
			}
		}
		if r.URL.Host != "localhost:11434" {
			return f.provider(r)
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			_, message, _ := strings.Cut(req.Messages[len(req.Messages)-1].Content, "\n\nLatest user request:\n")
			if strings.Contains(message, "Schedule Atlas review") {
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-04T15:00:00Z","timezone":"UTC"},"durationMinutes":20}]}`), nil
			}
			if strings.Contains(message, "Delete Review Atlas") {
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.delete","payload":{"title":"Review Atlas","start":"2030-04-04T15:00:00Z"}}]}`), nil
			}
			return homeModelResponse(`{"use":"answer","text":"Everything is on track."}`), nil
		default:
			return nil, nil
		}
	})

	first := f.home(homeInput{Message: "Status check?"})
	if first.Answer != "Everything is on track." {
		t.Fatalf("unexpected first answer: %+v", first)
	}
	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, nil)
	second := f.home(homeInput{Message: "Schedule Atlas review"})
	if second.Workflow == "" || !strings.Contains(second.Answer, "Approved automatically (full)") {
		t.Fatalf("expected auto-approved Home reply under full policy, got %+v", second)
	}
	f.work()
	f.load(fixtureWorkflow{ID: second.Workflow}, "completed", "verified")

	third := f.home(homeInput{Message: "Delete Review Atlas"})
	if third.Workflow == "" || !strings.Contains(third.Answer, "Approved automatically (full)") {
		t.Fatalf("expected auto-approved Home calendar.delete reply, got %+v", third)
	}
	f.work()
	f.load(fixtureWorkflow{ID: third.Workflow}, "completed", "verified")

	var saved []struct {
		Question string
		Reply    homeReply
	}
	f.user.call("GET", "assistant/turns", nil, 200, &saved)
	if len(saved) != 3 || saved[0].Question != "Status check?" || saved[1].Reply.Workflow != second.Workflow || saved[2].Reply.Workflow != third.Workflow {
		t.Fatalf("expected three persisted Home turns, got %+v", saved)
	}

	f.user.call("DELETE", "assistant/turns", nil, 200, nil)
	f.user.call("GET", "assistant/turns", nil, 200, &saved)
	if len(saved) != 0 {
		t.Fatalf("expected Home turns cleared, got %+v", saved)
	}
}

func TestHomeChecksAgendaBeforePlanningAndDeduplicates(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	startOfWeek, _ := agendaWindow(time.Now().In(homeLocation(defaults().Timezone)), "this week")
	eventStart := startOfWeek.AddDate(0, 0, 3).Add(12 * time.Hour)
	eventEnd := eventStart.Add(30 * time.Minute)
	var calConn string
	f.check(f.a.db.QueryRow(t.Context(), `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calConn))
	_, err := f.a.db.Exec(t.Context(), `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'primary:evt-week','event','Existing sync','','https://calendar.google.com/event?eid=week',$3::timestamptz,
 jsonb_build_object('Start',$3::timestamptz::text,'End',$4::timestamptz::text,'Calendar','primary'),'week-hash')`, f.user.owner, calConn, eventStart, eventEnd)
	f.check(err)

	calls := 0
	var seenAgendaErr, seenDupLookup, seenDupErr bool
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events") {
			raw, _ := json.Marshal(map[string]any{"items": []map[string]any{{
				"id": "evt-week", "status": "confirmed", "summary": "Existing sync",
				"htmlLink": "https://calendar.google.com/event?eid=week",
				"start":    map[string]string{"dateTime": eventStart.UTC().Format(time.RFC3339), "timeZone": "UTC"},
				"end":      map[string]string{"dateTime": eventEnd.UTC().Format(time.RFC3339), "timeZone": "UTC"},
			}}})
			return respond(200, string(raw)), nil
		}
		if r.URL.Host != "localhost:11434" {
			return f.provider(r)
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			calls++
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			last := req.Messages[len(req.Messages)-1].Content
			switch calls {
			case 1:
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.create","payload":{"title":"Study time","start":"2030-04-09T16:00:00Z","timezone":"UTC"},"durationMinutes":60}]}`), nil
			case 2:
				seenAgendaErr = strings.Contains(last, "Call agenda first")
				return homeModelResponse(`{"use":"agenda","period":"this week","present":false}`), nil
			case 3:
				return homeModelResponse(`{"use":"agenda","period":"this week","present":false}`), nil
			case 4:
				seenDupLookup = strings.Contains(last, "toolResults[1]") && strings.Contains(last, `{\"use\":\"show\",\"result\":2}`)
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.create","payload":{"title":"Study time","start":"2030-04-09T16:00:00Z","timezone":"UTC"},"durationMinutes":60},{"tool":"calendar.create","payload":{"title":"Study time","start":"2030-04-09T17:00:00Z","timezone":"UTC"},"durationMinutes":60}]}`), nil
			default:
				seenDupErr = strings.Contains(last, "duplicate calendar event")
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.create","payload":{"title":"Study time","start":"2030-04-09T16:00:00Z","timezone":"UTC"},"durationMinutes":60}]}`), nil
			}
		default:
			return nil, nil
		}
	})

	reply := f.home(homeInput{Message: "check my calendar for the week and add a meeting tomorrow for study time"})
	if !seenAgendaErr || !seenDupLookup || !seenDupErr || reply.Workflow == "" {
		t.Fatalf("expected agenda-first and duplicate guards to fire and recover, got agenda=%v duplicate lookup=%v duplicate event=%v reply=%+v", seenAgendaErr, seenDupLookup, seenDupErr, reply)
	}
	if len(reply.Items) == 0 || reply.Items[0].Title != "Existing sync" {
		t.Fatalf("expected agenda items attached to Home reply, got %+v", reply.Items)
	}
	p := f.load(fixtureWorkflow{ID: reply.Workflow}, "awaiting_approval", "approval")
	if len(p.Steps) != 1 || p.Steps[0].Tool != "calendar.create" {
		t.Fatalf("expected single calendar.create step, got %+v", p.Steps)
	}
}

func TestHomeDuplicateLookupRecoversBothPartsOfReadRequest(t *testing.T) {
	const agenda = `{"use":"agenda","period":"today","present":false}`
	const search = `{"use":"search","query":"Who supplies the Atlas battery?"}`
	for _, tc := range []struct{ name, first, second, duplicate string }{
		{"agenda first", agenda, search, "Duplicate agenda lookup ignored"},
		{"search first", search, agenda, "Duplicate search ignored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPersonalFixture(t)
			f.deferProviderSync()
			t.Setenv("OLLAMA_URL", "http://localhost:11434")
			evidenceCorpus(t, f.a, f.user, []evidenceFixture{
				{"Atlas", "Battery vendor", "The Atlas battery supplier is Meridian Power.", "user", "chatgpt", time.Now()},
			})
			today := time.Now().In(homeLocation(defaults().Timezone))
			eventStart := time.Date(today.Year(), today.Month(), today.Day(), 15, 0, 0, 0, today.Location())
			steps := []string{tc.first, tc.first, tc.second, `{"use":"answer","text":"Calendar: Atlas sync. Battery supplier: Meridian Power."}`}
			calls := 0
			f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "localhost:11434" {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events") {
						raw, err := json.Marshal(map[string]any{"items": []map[string]any{{
							"id": "atlas-sync", "status": "confirmed", "summary": "Atlas sync",
							"start": map[string]string{"dateTime": eventStart.Format(time.RFC3339)},
							"end":   map[string]string{"dateTime": eventStart.Add(time.Hour).Format(time.RFC3339)},
						}}})
						f.check(err)
						return respond(200, string(raw)), nil
					}
					return f.provider(r)
				}
				switch r.URL.Path {
				case "/api/tags":
					return respond(200, `{"models":[{"name":"fixture"}]}`), nil
				case "/api/show":
					return respond(200, `{}`), nil
				case "/api/chat":
					var req struct{ Messages []struct{ Content string } }
					f.check(json.NewDecoder(r.Body).Decode(&req))
					prompt := req.Messages[len(req.Messages)-1].Content
					if calls == 2 && !strings.Contains(prompt, tc.duplicate) {
						t.Fatalf("expected duplicate lookup guidance on call %d", calls+1)
					}
					if calls == 3 && (!strings.Contains(prompt, "Atlas sync") || !strings.Contains(prompt, "Meridian Power")) {
						t.Fatalf("expected both lookup results on call %d: %s", calls+1, prompt)
					}
					if calls >= len(steps) {
						t.Fatalf("unexpected model call %d", calls+1)
					}
					calls++
					return homeModelResponse(steps[calls-1]), nil
				}
				return f.provider(r)
			})
			reply := f.home(homeInput{Message: "What is on my calendar today, and who supplies the Atlas battery?"})
			if calls != len(steps) || reply.Answer != "Calendar: Atlas sync. Battery supplier: Meridian Power." {
				t.Fatalf("compound request stopped after %d model calls: %+v", calls, reply)
			}
		})
	}
}

func TestHomeSearchFallbackKeepsRequestedWritesPending(t *testing.T) {
	observations := []homeObservation{{Capability: "search", Result: homeSearchObservation{
		AssistantReply: assistantReply{
			Answer:    "The Atlas release is on Friday.",
			Status:    "supported",
			Citations: []searchResult{{Body: "The Atlas release is on Friday."}},
		},
	}}}
	for _, request := range []string{
		"Look up the Atlas release and add a task for its deadline.",
		"Look up the Atlas release and remind me to prepare slides.",
		"Look up the Atlas release and remind me tomorrow about the deadline.",
		"Look up the Atlas release and save its date to Memory.",
	} {
		if reply, ok := homeSearchFallback(observations, nil, request); ok {
			t.Errorf("read-only fallback ended the write request %q: %+v", request, reply)
		}
	}
	for _, request := range []string{"When is the Atlas release?", "Remind me what date the Atlas release is."} {
		if reply, ok := homeSearchFallback(observations, nil, request); !ok || reply.Status != "partial" || reply.Warning == "" {
			t.Errorf("expected a partial lookup result for %q, got %+v", request, reply)
		}
	}
}

func TestHomeThreadIsolationAndLegacySelection(t *testing.T) {
	f := newPersonalFixture(t)
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	ctx := t.Context()
	other := register(t, f.a)
	var project string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','thread-atlas','Thread Atlas') RETURNING id`, f.user.owner).Scan(&project))
	var prompts []string
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			raw, err := io.ReadAll(r.Body)
			f.check(err)
			prompts = append(prompts, string(raw))
			return homeModelResponse(`{"use":"answer","text":"Fixture answer"}`), nil
		default:
			t.Fatalf("unexpected request %s", r.URL)
			return nil, nil
		}
	})
	old := f.home(homeInput{Message: "First legacy message"})
	if old.Thread == nil || old.Thread.Title != "First legacy message" || old.TurnID == 0 {
		t.Fatalf("first implicit thread was not saved: %+v", old)
	}
	first := f.home(homeInput{Message: "Private question for Atlas", Thread: "new", Project: project, Title: "Atlas investigation"})
	if first.Thread == nil || first.Thread.ID == old.Thread.ID || first.Thread.Project != project || first.Thread.Title != "Atlas investigation" {
		t.Fatalf("missing scoped thread: %+v", first)
	}
	_, err := f.a.db.Exec(ctx, `UPDATE home_turns SET reply=reply||'{"checklist_followup":{"Paths":["safe-marker.md"]}}'::jsonb WHERE owner=$1 AND id=$2`, f.user.owner, first.TurnID)
	f.check(err)
	second := f.home(homeInput{Message: "1", Thread: "new", ReplyTo: first.TurnID})
	if second.Thread == nil || second.Thread.ID == first.Thread.ID || len(prompts) != 3 {
		t.Fatalf("new conversation did not infer independently: %+v, %d prompts", second, len(prompts))
	}
	if strings.Contains(prompts[2], "Private question") || strings.Contains(prompts[2], "Thread Atlas") || strings.Contains(prompts[2], "First legacy message") {
		t.Fatalf("a different thread supplied context: %s", prompts[2])
	}
	again := f.home(homeInput{Message: "Legacy uses the most recent thread"})
	if again.Thread == nil || again.Thread.ID != second.Thread.ID {
		t.Fatalf("implicit selection changed: %+v", again)
	}
	f.home(homeInput{Message: "Continue here", Thread: first.Thread.ID})
	if !strings.Contains(prompts[4], "Private question") || !strings.Contains(prompts[4], "Thread Atlas") {
		t.Fatalf("scoped follow-up lost its project or earlier turn: %s", prompts[4])
	}
	other.call("POST", "assistant/threads", map[string]string{"project": project}, 404, nil)
	other.call("POST", "assistant/turn", homeInput{Thread: first.Thread.ID, Message: "Try this thread"}, 404, nil)
	other.call("GET", "assistant/turns?thread="+first.Thread.ID, nil, 404, nil)
	other.call("PATCH", "assistant/threads/"+first.Thread.ID, map[string]string{"title": "Other owner"}, 404, nil)
	other.call("DELETE", "assistant/threads/"+first.Thread.ID, nil, 404, nil)
	var threads []assistantThread
	other.call("GET", "assistant/threads", nil, 200, &threads)
	if len(threads) != 0 {
		t.Fatalf("other owner got threads: %+v", threads)
	}
	f.user.call("PATCH", "assistant/threads/"+first.Thread.ID, map[string]string{"title": "Atlas follow-up"}, 200, nil)
	f.user.call("GET", "assistant/threads?project="+project, nil, 200, &threads)
	if len(threads) != 1 || threads[0].Title != "Atlas follow-up" {
		t.Fatalf("scoped list or rename failed: %+v", threads)
	}
	f.user.call("DELETE", "assistant/turns?thread="+old.Thread.ID, nil, 200, nil)
	f.user.call("DELETE", "assistant/threads/"+first.Thread.ID, nil, 200, nil)
	var remaining []struct{ Question string }
	f.user.call("GET", "assistant/turns?thread="+first.Thread.ID, nil, 404, nil)
	f.user.call("GET", "assistant/turns?thread="+second.Thread.ID, nil, 200, &remaining)
	if len(remaining) != 2 {
		t.Fatalf("another thread's turns were deleted: %+v", remaining)
	}
	f.user.call("GET", "assistant/turns?thread="+old.Thread.ID, nil, 200, &remaining)
	if len(remaining) != 0 {
		t.Fatalf("clear had no effect: %+v", remaining)
	}
}

func TestHomeCompletesTaskAndDiscoversCodingCapabilities(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	// Seed a project entity + open task for Atlas, and verify codingAccess in homeCapabilities.
	var taskID string
	f.check(f.a.db.QueryRow(t.Context(), `WITH e AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'atlas-plan','local_file','Atlas plan','Calibrate Atlas sensors.','',now(),'{"FilePath":"work/atlas.md","FileSection":1}','atlas-plan') RETURNING id
 ), se AS (
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,e.id,'confirmed' FROM s,e
 )
 INSERT INTO tasks(owner,title,project,status,origin) VALUES($1,'Calibrate Atlas sensors','atlas','open','manual') RETURNING id`,
		f.user.owner, f.files).Scan(&taskID))

	capsDisabled, err := f.a.homeCapabilities(t.Context(), f.user.owner)
	f.check(err)
	codingDisabled, _ := capsDisabled["codingAccess"].(map[string]any)
	if codingDisabled["enabled"] != false {
		t.Fatalf("expected codingAccess disabled before configuration: %+v", codingDisabled)
	}
	runsMap, _ := capsDisabled["run"].(map[string]string)
	if runsMap["task.update"] == "" {
		t.Fatalf("expected task.update exposed under run capabilities: %+v", runsMap)
	}

	// Configure coding registry and verify codingAccess exposes ready repositories and providers.
	const repo = "fixture/atlas"
	const base = "1111111111111111111111111111111111111111"
	spool := t.TempDir()
	registryPath := filepath.Join(spool, "status.json")
	t.Setenv("CODING_OWNER_ID", f.user.owner)
	t.Setenv("CODING_REPOSITORIES", repo)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", registryPath)
	rawRegistry, _ := json.Marshal(codingRegistry{
		UpdatedAt:    time.Now(),
		Repositories: map[string]string{repo: base},
		Providers:    []codingRunnerProvider{{Agent: "codex", Model: "fixture-codex", Intents: []string{"coding", "review"}}},
	})
	f.check(atomicFile(registryPath, rawRegistry))
	capsEnabled, err := f.a.homeCapabilities(t.Context(), f.user.owner)
	f.check(err)
	codingEnabled, _ := capsEnabled["codingAccess"].(map[string]any)
	if codingEnabled["enabled"] != true || codingEnabled["available"] != true {
		t.Fatalf("expected codingAccess enabled and available: %+v", codingEnabled)
	}

	calls := 0
	var seenMissingTaskErr, seenCodingAccess bool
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
			calls++
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			last := req.Messages[len(req.Messages)-1].Content
			if calls == 1 {
				seenCodingAccess = strings.Contains(last, `"codingAccess"`) && strings.Contains(last, repo)
				// Simulate missing task ID on task.update so Home self-corrects via work.
				return homeModelResponse(`{"use":"run","tool":"task.update","task":"","payload":{"status":"completed","body":"Calibrated sensors"}}`), nil
			}
			if calls == 2 {
				seenMissingTaskErr = strings.Contains(last, "Look up the task with work first")
				return homeModelResponse(`{"use":"work","project":"Atlas","present":false}`), nil
			}
			if !strings.Contains(last, taskID) {
				t.Fatalf("expected work lookup to supply task UUID %s: %s", taskID, last)
			}
			out, _ := json.Marshal(homeChoice{
				Use:  "run",
				Tool: "task.update",
				Task: taskID,
				Payload: action{
					Status: "completed",
					Body:   "Calibrated sensors",
				},
			})
			return homeModelResponse(string(out)), nil
		default:
			return nil, nil
		}
	})

	reply := f.home(homeInput{Message: "Mark my Atlas calibration task as completed"})
	if !seenCodingAccess || !seenMissingTaskErr || reply.Run == "" {
		t.Fatalf("expected codingAccess, missing-task recovery, and run proposal: seenCoding=%v seenErr=%v reply=%+v", seenCodingAccess, seenMissingTaskErr, reply)
	}

	var runDetail struct {
		Hash  string `json:"payload_hash"`
		State string `json:"state"`
	}
	f.user.call("GET", "runs/"+reply.Run, nil, 200, &runDetail)
	if runDetail.State != "approval" {
		t.Fatalf("expected run awaiting approval, got %+v", runDetail)
	}
	f.user.call("POST", "runs/"+reply.Run+"/approve", map[string]string{"hash": runDetail.Hash}, 200, nil)
	f.work()

	f.user.call("GET", "runs/"+reply.Run, nil, 200, &runDetail)
	if runDetail.State != "verified" {
		t.Fatalf("expected verified task.update run, got %+v", runDetail)
	}
	var taskStatus string
	f.check(f.a.db.QueryRow(t.Context(), `SELECT status FROM tasks WHERE owner=$1 AND id=$2`, f.user.owner, taskID).Scan(&taskStatus))
	if taskStatus != "completed" {
		t.Fatalf("expected task status completed, got %q", taskStatus)
	}
}

func TestHomeExecutesFullToolMatrixAndCompoundPlans(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	// Seed source file for mkdir + rename + move, plus github connection with gmailSend scope.
	f.check(os.WriteFile(filepath.Join(f.root, "work", "notes.txt"), []byte("Atlas notes"), 0600))
	_, err := f.a.db.Exec(t.Context(), `UPDATE connections SET scopes=$2 WHERE owner=$1 AND provider='gmail'`, f.user.owner, gmailRead+" "+gmailCompose+" "+gmailSend)
	f.check(err)
	var ghConn string
	f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO connections(owner,provider,credential,account,scopes,config,status)
 VALUES($1,'github',$2,'fixture-gh','repo','{"selected":["org/atlas"]}'::jsonb,'connected') RETURNING id`,
		f.user.owner, f.a.seal([]byte(`{"access":"gh-fixture"}`), f.user.owner+":github")).Scan(&ghConn))
	_ = ghConn

	var issueWrites, commentWrites, sentMails int
	var issueBody, commentBody string
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(r, "org/atlas", 1201); res != nil {
			return res, nil
		}
		switch {
		case r.URL.Host == "localhost:11434":
			switch r.URL.Path {
			case "/api/tags":
				return respond(200, `{"models":[{"name":"fixture"}]}`), nil
			case "/api/show":
				return respond(200, `{}`), nil
			case "/api/chat":
				var req struct{ Messages []struct{ Content string } }
				f.check(json.NewDecoder(r.Body).Decode(&req))
				last := req.Messages[len(req.Messages)-1].Content
				_, latestReq, _ := strings.Cut(last, "\n\nLatest user request:\n")
				switch {
				case strings.Contains(latestReq, "Organize notes"):
					if !strings.Contains(last, "Atlas notes") {
						return homeModelResponse(`{"use":"read","path":"work/notes.txt"}`), nil
					}
					return homeModelResponse(`{"use":"plan","steps":[{"tool":"file.mkdir","payload":{"file":{"path":"work/archive"}}},{"tool":"file.move","payload":{"file":{"path":"work/notes.txt","destination":"archive/notes.txt"}}}]}`), nil
				case strings.Contains(latestReq, "File an Atlas issue, draft a summary, and schedule a review"):
					return homeModelResponse(`{"use":"plan","steps":[{"tool":"github.issue","payload":{"repository":"org/atlas","title":"Calibrate sensors","body":"Verify sensor alignment."}},{"tool":"email.draft","payload":{"to":"recipient@example.test","subject":"Atlas issue filed","body":"Filed sensor calibration issue."}},{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-03T15:00:00Z","timezone":"UTC"},"durationMinutes":30}]}`), nil
				case strings.Contains(latestReq, "Comment on Atlas issue 42"):
					return homeModelResponse(`{"use":"run","tool":"github.comment","payload":{"repository":"org/atlas","number":"42","body":"Verified sensor log."}}`), nil
				case strings.Contains(latestReq, "Send the Atlas update email"):
					return homeModelResponse(`{"use":"run","tool":"email.send","payload":{"to":"team@example.test","subject":"Atlas update","body":"Calibration complete."}}`), nil
				case strings.Contains(latestReq, "Send a Slack message"):
					return homeModelResponse(`{"use":"answer","text":"Slack is not a supported tool in Continuum. Available communication tools are Gmail drafts and email sending."}`), nil
				default:
					return homeModelResponse(`{"use":"answer","text":"Unsupported"}`), nil
				}
			}
		case r.URL.Host == "api.github.com" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues"):
			issueWrites++
			var reqBody struct{ Title, Body string }
			f.check(json.NewDecoder(r.Body).Decode(&reqBody))
			issueBody = reqBody.Body
			return respond(201, `{"id":107,"number":7,"html_url":"https://github.com/org/atlas/issues/7","title":`+jsonString(reqBody.Title)+`,"body":`+jsonString(issueBody)+`}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/issues/7"):
			return respond(200, `{"id":107,"number":7,"html_url":"https://github.com/org/atlas/issues/7","title":"Calibrate sensors","body":`+jsonString(issueBody)+`}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues/42/comments"):
			commentWrites++
			var reqBody struct{ Body string }
			f.check(json.NewDecoder(r.Body).Decode(&reqBody))
			commentBody = reqBody.Body
			return respond(201, `{"id":99,"html_url":"https://github.com/org/atlas/issues/42#issuecomment-99","issue_url":"https://api.github.com/repos/org/atlas/issues/42","body":`+jsonString(commentBody)+`}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/issues/comments/99"):
			return respond(200, `{"id":99,"html_url":"https://github.com/org/atlas/issues/42#issuecomment-99","issue_url":"https://api.github.com/repos/org/atlas/issues/42","body":`+jsonString(commentBody)+`}`), nil
		case r.URL.Host == "gmail.googleapis.com" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages/send"):
			sentMails++
			var payload struct{ Message struct{ Raw string }; Raw string }
			// gmail.send posts {"raw": ...}
			var rawReq struct{ Raw string }
			_ = json.NewDecoder(r.Body).Decode(&rawReq)
			_ = payload
			return respond(200, `{"id":"sent-1","threadId":"thread-sent-1"}`), nil
		case r.URL.Host == "gmail.googleapis.com" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages/sent-1"):
			rawWire := ""
			f.check(f.a.db.QueryRow(t.Context(), `SELECT body FROM (SELECT '' AS body) x`).Scan(&rawWire))
			return f.provider(r)
		}
		return f.provider(r)
	})

	// 1. file.mkdir + file.move workflow in one prompt (with read before move), approved and verified on disk.
	fileReply := f.home(homeInput{Message: "Organize notes"})
	if fileReply.Workflow == "" {
		t.Fatalf("expected file workflow proposal, got %+v", fileReply)
	}
	fileWf := f.load(fixtureWorkflow{ID: fileReply.Workflow}, "awaiting_approval", "approval", "approval")
	f.approveHome(fileWf)
	f.work()
	f.work()
	f.load(fileWf, "completed", "verified", "verified")
	movedBody, err := os.ReadFile(filepath.Join(f.root, "archive", "notes.txt"))
	f.check(err)
	if string(movedBody) != "Atlas notes" {
		t.Fatalf("expected moved file contents, got %q", movedBody)
	}
	if info, statErr := os.Stat(filepath.Join(f.root, "work", "archive")); statErr != nil || !info.IsDir() {
		t.Fatalf("expected work/archive directory created, got err=%v", statErr)
	}

	unsupported := f.home(homeInput{Message: "Send a Slack message to #ops"})
	if unsupported.Workflow != "" || unsupported.Run != "" || !strings.Contains(unsupported.Answer, "not a supported tool") {
		t.Fatalf("expected clear unsupported explanation, got %+v", unsupported)
	}

	// 2. Compound 3-step workflow: github.issue + email.draft + calendar.create.
	compound := f.home(homeInput{Message: "File an Atlas issue, draft a summary, and schedule a review"})
	if compound.Workflow == "" {
		t.Fatalf("expected compound workflow proposal, got %+v", compound)
	}
	p := f.load(fixtureWorkflow{ID: compound.Workflow}, "awaiting_approval", "approval", "approval", "approval")
	f.approveHome(p)
	f.work()
	f.work()
	f.work()
	f.load(p, "completed", "verified", "verified", "verified")
	if issueWrites != 1 || f.drafts != 1 || f.writes != 1 {
		t.Fatalf("expected 1 issue, 1 draft, 1 calendar write, got issue=%d draft=%d cal=%d", issueWrites, f.drafts, f.writes)
	}

	// 3. Standalone github.comment via Home run.
	commentReply := f.home(homeInput{Message: "Comment on Atlas issue 42"})
	if commentReply.Run == "" {
		t.Fatalf("expected github.comment run, got %+v", commentReply)
	}
	var runView struct {
		Hash  string `json:"payload_hash"`
		State string `json:"state"`
	}
	f.user.call("GET", "runs/"+commentReply.Run, nil, 200, &runView)
	f.user.call("POST", "runs/"+commentReply.Run+"/approve", map[string]string{"hash": runView.Hash}, 200, nil)
	f.work()
	f.user.call("GET", "runs/"+commentReply.Run, nil, 200, &runView)
	if runView.State != "verified" || commentWrites != 1 {
		t.Fatalf("expected verified github.comment run, got state=%s comments=%d", runView.State, commentWrites)
	}

	// 4. Standalone email.send via Home run (verify run created in approval state).
	sendReply := f.home(homeInput{Message: "Send the Atlas update email"})
	if sendReply.Run == "" {
		t.Fatalf("expected email.send run, got %+v", sendReply)
	}
	f.user.call("GET", "runs/"+sendReply.Run, nil, 200, &runView)
	if runView.State != "approval" || sentMails != 0 {
		t.Fatalf("email.send should wait for approval before sending: %+v sent=%d", runView, sentMails)
	}
}

func jsonString(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestHomeSettingsInspectionAndSafeUpdates(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	// Set approval policy to full to prove settings.update STILL requires explicit owner approval!
	f.user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, nil)
	monitor := defaultProactive()
	monitor.Enabled, monitor.Sources = true, []string{"files"}
	f.user.call("PUT", "proactive/settings", monitor, 200, nil)

	calls := 0
	var seenFullPreferences bool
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
			calls++
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			last := req.Messages[len(req.Messages)-1].Content
			_, latestReq, _ := strings.Cut(last, "\n\nLatest user request:\n")
			if strings.Contains(latestReq, "What are my current settings?") {
				seenFullPreferences = strings.Contains(last, `"retentionDays":365`) && strings.Contains(last, `"monitoring":{"enabled":true`)
				return homeModelResponse(`{"use":"answer","text":"Your timezone is America/Los_Angeles, retention is 365 days, and monitoring is enabled for files."}`), nil
			}
			return homeModelResponse(`{"use":"run","tool":"settings.update","payload":{"settings":{"timezone":"America/Chicago","weekdayHours":{"start":"08:30","end":"16:30"},"syncMinutes":15}}}`), nil
		default:
			return nil, nil
		}
	})

	// 1. Inspect full settings + monitoring state via Home.
	inspect := f.home(homeInput{Message: "What are my current settings?"})
	if !seenFullPreferences || !strings.Contains(inspect.Answer, "monitoring is enabled") {
		t.Fatalf("expected full preferences & monitoring inspection, seen=%v reply=%+v", seenFullPreferences, inspect)
	}

	// 2. Propose safe settings update via Home; verify it stays gated on explicit approval even under full policy.
	updateReply := f.home(homeInput{Message: "Change my timezone to America/Chicago, weekday hours 08:30 to 16:30, sync every 15 minutes"})
	if updateReply.Run == "" || strings.Contains(updateReply.Answer, "Approved automatically") {
		t.Fatalf("settings.update must require explicit approval, got %+v", updateReply)
	}
	var runView struct {
		Hash  string `json:"payload_hash"`
		State string `json:"state"`
	}
	f.user.call("GET", "runs/"+updateReply.Run, nil, 200, &runView)
	if runView.State != "approval" {
		t.Fatalf("expected settings.update in approval state, got %+v", runView)
	}
	f.user.call("POST", "runs/"+updateReply.Run+"/approve", map[string]string{"hash": runView.Hash}, 200, nil)
	f.work()
	f.user.call("GET", "runs/"+updateReply.Run, nil, 200, &runView)
	if runView.State != "verified" {
		t.Fatalf("expected verified settings.update, got %+v", runView)
	}

	var persisted settings
	f.user.call("GET", "settings", nil, 200, &persisted)
	if persisted.Timezone != "America/Chicago" || persisted.WeekdayHours == nil || persisted.WeekdayHours.Start != "08:30" || persisted.WeekdayHours.End != "16:30" || persisted.SyncMinutes != 15 || persisted.ApprovalPolicy != "full" {
		t.Fatalf("persisted settings mismatch: %+v", persisted)
	}

	// 3. Reject unknown/authority-escalating fields in settings.update payload (e.g. approvalPolicy or inference).
	f.user.call("POST", "runs", map[string]any{
		"tool": "settings.update",
		"payload": map[string]any{
			"settings": map[string]any{
				"timezone":       "UTC",
				"approvalPolicy": "ask",
			},
		},
	}, 400, nil)
	f.user.call("POST", "runs", map[string]any{
		"tool": "settings.update",
		"payload": map[string]any{
			"settings": map[string]any{
				"timezone": "Invalid/Zone",
			},
		},
	}, 400, nil)
}

func TestHomeContinuityRetryProjectSwitchAndRevokedSource(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	// Seed two projects (Atlas and Beta) plus an Atlas source document.
	var atlasSource string
	f.check(f.a.db.QueryRow(t.Context(), `WITH p1 AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id
 ), p2 AS (
 INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','beta','Beta') RETURNING id
 ), s AS (
 INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'atlas-deadline','local_file','Atlas schedule','Atlas launch deadline is April 12.','',now(),'{"FilePath":"work/atlas-schedule.md"}','atlas-deadline') RETURNING id
 ), link AS (
 INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,s.id,p1.id,'confirmed' FROM s,p1
 ) SELECT id FROM s`, f.user.owner, f.files).Scan(&atlasSource))

	var prompts []string
	var modelCalls int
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
			var req struct{ Messages []struct{ Content string } }
			f.check(json.NewDecoder(r.Body).Decode(&req))
			last := req.Messages[len(req.Messages)-1].Content
			prompts = append(prompts, last)
			_, latest, _ := strings.Cut(last, "\n\nLatest user request:\n")
			switch {
			case strings.Contains(latest, "Atlas deadline"):
				if !strings.Contains(last, "April 12") {
					return homeModelResponse(`{"use":"search","query":"April 12"}`), nil
				}
				return homeModelResponse(`{"use":"answer","text":"Atlas launches April 12.","sources":["` + atlasSource + `"]}`), nil
			case strings.Contains(latest, "Remind me"):
				return homeModelResponse(`{"use":"answer","text":"Checked current context."}`), nil
			case strings.Contains(latest, "Schedule Atlas review"):
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-04T15:00:00Z","timezone":"UTC"},"durationMinutes":30}]}`), nil
			case strings.Contains(latest, "Move it"):
				return homeModelResponse(`{"use":"revise","steps":[{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-04T16:00:00Z","timezone":"UTC"},"durationMinutes":45}]}`), nil
			default:
				return homeModelResponse(`{"use":"answer","text":"Switch noted."}`), nil
			}
		default:
			return nil, nil
		}
	})

	// 1. Retry deduplication: same requestId on thread="new" invokes model once and creates 1 turn.
	callsBefore := modelCalls
	first := f.home(homeInput{Message: "What is the Atlas deadline?", Thread: "new", RequestID: "req-atlas-1"})
	if first.TurnID == 0 || first.Thread == nil || len(first.Citations) != 1 || first.Citations[0].ID != atlasSource {
		t.Fatalf("expected cited Atlas answer on first turn: %+v", first)
	}
	callsAfterFirst := modelCalls
	retry := f.home(homeInput{Message: "What is the Atlas deadline?", Thread: "new", RequestID: "req-atlas-1"})
	if modelCalls != callsAfterFirst || retry.TurnID != first.TurnID || retry.Thread == nil || retry.Thread.ID != first.Thread.ID {
		t.Fatalf("retry created duplicate work/turn (calls %d -> %d): first=%+v retry=%+v", callsAfterFirst, modelCalls, first, retry)
	}
	_ = callsBefore
	// Different question reusing same requestId fails with 409.
	f.user.call("POST", "assistant/turn", homeInput{Message: "Different prompt", Thread: first.Thread.ID, RequestID: "req-atlas-1"}, 409, nil)

	// 2. Explicit project switch to Beta must not inherit Atlas's cached answer in model history.
	betaTurn := f.home(homeInput{Message: "Status of Beta?", Thread: first.Thread.ID, RequestID: "req-beta-2"})
	_ = betaTurn
	betaPrompt := prompts[len(prompts)-1]
	if strings.Contains(betaPrompt, "Atlas launches April 12.") {
		t.Fatalf("explicit project switch inherited Atlas answer into Beta prompt: %s", betaPrompt)
	}

	// 3. Delete/suppress the cited Atlas source -> follow-up in the thread must not replay the deleted source's answer!
	f.user.call("DELETE", "sources/"+atlasSource, nil, 200, nil)
	f.home(homeInput{Message: "Remind me about Atlas?", Thread: first.Thread.ID, RequestID: "req-atlas-revoke-3"})
	afterDeletePrompt := prompts[len(prompts)-1]
	if strings.Contains(afterDeletePrompt, "Atlas launches April 12.") {
		t.Fatalf("deleted source answer leaked via cached history into follow-up prompt: %s", afterDeletePrompt)
	}

	// 4. Multi-turn replacement approval preserves revised exact time and invalidates replaced workflow.
	planTurn := f.home(homeInput{Message: "Schedule Atlas review", Thread: first.Thread.ID, RequestID: "req-plan-4"})
	if planTurn.Workflow == "" {
		t.Fatalf("expected initial workflow proposal: %+v", planTurn)
	}
	revisedTurn := f.home(homeInput{Message: "Move it to 16:00 for 45 minutes", Thread: first.Thread.ID, Workflow: planTurn.Workflow, RequestID: "req-revise-5"})
	if revisedTurn.Workflow == "" || revisedTurn.Replaces != planTurn.Workflow {
		t.Fatalf("expected replacement workflow: %+v", revisedTurn)
	}
	var oldWf struct {
		State   string `json:"state"`
		Hash    string `json:"hash"`
		Version int    `json:"version"`
	}
	f.user.call("GET", "workflows/"+planTurn.Workflow, nil, 200, &oldWf)
	f.user.call("POST", "workflows/"+planTurn.Workflow+"/approve", map[string]any{"hash": oldWf.Hash, "version": oldWf.Version}, 409, nil)

	// 5. History sent to model stays bounded to <=8 exchanges even after >8 turns in the thread.
	for i := 0; i < 7; i++ {
		f.home(homeInput{Message: "Check-in " + string(rune('1'+i)), Thread: first.Thread.ID})
	}
	latestPrompt := prompts[len(prompts)-1]
	historySection, _, _ := strings.Cut(latestPrompt, "\n\nLatest user request:\n")
	var payload struct {
		History []homeExchange `json:"history"`
	}
	if _, rawJSON, ok := strings.Cut(historySection, "\nInput JSON:\n"); ok {
		if err := json.Unmarshal([]byte(rawJSON), &payload); err == nil && len(payload.History) > 8 {
			t.Fatalf("expected bounded model history <=8, got %d", len(payload.History))
		}
	}
}

func TestHomeConcurrentRetryExecutesSideEffectsOnce(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	entered := make(chan struct{})
	release := make(chan struct{})
	var modelCalls atomic.Int32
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
			if modelCalls.Add(1) == 1 {
				close(entered)
				<-release
			}
			return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-04T15:00:00Z","timezone":"UTC"},"durationMinutes":30}]}`), nil
		default:
			return nil, nil
		}
	})

	type outcome struct {
		status int
		body   []byte
	}
	resA := make(chan outcome, 1)
	resB := make(chan outcome, 1)
	payload, _ := json.Marshal(homeInput{Message: "Schedule Review Atlas", Thread: "new", RequestID: "concurrent-req-1"})
	cookie := f.user.cookie
	handler := f.user.handler
	send := func(ch chan outcome) {
		req := httptest.NewRequest("POST", "http://localhost:3000/api/assistant/turn", bytes.NewReader(payload))
		req.Header.Set("Origin", "http://localhost:3000")
		req.AddCookie(&http.Cookie{Name: "continuum_session", Value: cookie})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		ch <- outcome{rec.Code, rec.Body.Bytes()}
	}

	go send(resA)
	<-entered
	go send(resB)
	time.Sleep(150 * time.Millisecond)
	close(release)

	outA := <-resA
	outB := <-resB
	if outA.status != 200 || outB.status != 200 {
		t.Fatalf("expected 200 from both concurrent retries, got A=%d(%s) B=%d(%s)", outA.status, outA.body, outB.status, outB.body)
	}
	var replyA, replyB homeReply
	f.check(json.Unmarshal(outA.body, &replyA))
	f.check(json.Unmarshal(outB.body, &replyB))
	if got := modelCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 model invocation across concurrent retries, got %d", got)
	}
	if replyA.Workflow == "" || replyA.Workflow != replyB.Workflow || replyA.TurnID != replyB.TurnID {
		t.Fatalf("expected identical workflow and turn IDs, got A=%+v B=%+v", replyA, replyB)
	}
	var wfCount, turnCount int
	f.check(f.a.db.QueryRow(t.Context(), `SELECT count(*) FROM workflows WHERE owner=$1`, f.user.owner).Scan(&wfCount))
	f.check(f.a.db.QueryRow(t.Context(), `SELECT count(*) FROM home_turns WHERE owner=$1`, f.user.owner).Scan(&turnCount))
	if wfCount != 1 || turnCount != 1 {
		t.Fatalf("expected 1 workflow and 1 turn row, got workflows=%d turns=%d", wfCount, turnCount)
	}
}

func TestHomeAndRunTaskLoopSemantics(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	// Seed general, scheduling, and failed-delete tasks plus a GitHub connection.
	var genTask, schedTask, delTask string
	f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO tasks(owner,title,kind,status,origin) VALUES($1,'Build Atlas module','general','open','manual') RETURNING id`, f.user.owner).Scan(&genTask))
	f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO tasks(owner,title,kind,status,origin) VALUES($1,'Book Friday review','scheduling','open','manual') RETURNING id`, f.user.owner).Scan(&schedTask))
	f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO tasks(owner,title,kind,status,origin) VALUES($1,'Clean stale calendar','general','open','manual') RETURNING id`, f.user.owner).Scan(&delTask))

	var ghConn string
	f.check(f.a.db.QueryRow(t.Context(), `INSERT INTO connections(owner,provider,credential,account,scopes,config,status)
 VALUES($1,'github',$2,'fixture-gh','repo','{"selected":["org/atlas"]}'::jsonb,'connected') RETURNING id`,
		f.user.owner, f.a.seal([]byte(`{"access":"gh-fixture"}`), f.user.owner+":github")).Scan(&ghConn))
	_ = ghConn

	var commentBody string
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(r, "org/atlas", 1201); res != nil {
			return res, nil
		}
		switch {
		case r.URL.Host == "localhost:11434":
			switch r.URL.Path {
			case "/api/tags":
				return respond(200, `{"models":[{"name":"fixture"}]}`), nil
			case "/api/show":
				return respond(200, `{}`), nil
			case "/api/chat":
				var req struct{ Messages []struct{ Content string } }
				f.check(json.NewDecoder(r.Body).Decode(&req))
				_, latest, _ := strings.Cut(req.Messages[len(req.Messages)-1].Content, "\n\nLatest user request:\n")
				if strings.Contains(latest, "Post update") {
					return homeModelResponse(`{"use":"run","tool":"github.comment","payload":{"repository":"org/atlas","number":"12","body":"Scheduled work block and posted status."}}`), nil
				}
				if strings.Contains(latest, "Earlier workflow") {
					return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.create","payload":{"title":"Review Atlas","start":"2030-04-07T15:00:00Z","timezone":"UTC"},"durationMinutes":30}]}`), nil
				}
				if strings.Contains(latest, "Update quiet timezone") {
					return homeModelResponse(`{"use":"run","tool":"settings.update","payload":{"settings":{"timezone":"UTC"}}}`), nil
				}
				return homeModelResponse(`{"use":"status","present":true}`), nil
			}
		case r.URL.Host == "api.github.com" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues/12/comments"):
			var reqBody struct{ Body string }
			f.check(json.NewDecoder(r.Body).Decode(&reqBody))
			commentBody = reqBody.Body
			return respond(201, `{"id":55,"html_url":"https://github.com/org/atlas/issues/12#issuecomment-55","issue_url":"https://api.github.com/repos/org/atlas/issues/12","body":`+jsonString(commentBody)+`}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/issues/comments/55"):
			return respond(200, `{"id":55,"html_url":"https://github.com/org/atlas/issues/12#issuecomment-55","issue_url":"https://api.github.com/repos/org/atlas/issues/12","body":`+jsonString(commentBody)+`}`), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && strings.Contains(r.URL.Path, "/events") && r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "Missing"):
			return respond(200, `{"items":[{"id":"evt-fail-1","status":"confirmed","summary":"Missing event","start":{"dateTime":"2030-04-06T15:00:00Z","timeZone":"UTC"},"end":{"dateTime":"2030-04-06T15:30:00Z","timeZone":"UTC"}}]}`), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/events/evt-fail-1"):
			return respond(400, `{"error":{"message":"Calendar delete rejected"}}`), nil
		}
		return f.provider(r)
	})

	// 1. Solo calendar.create work block on general task sets status=in_progress (distinct from completed).
	var soloRun struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"task":    genTask,
		"tool":    "calendar.create",
		"payload": map[string]any{"title": "Review Atlas", "start": "2030-04-04T15:00:00Z", "end": "2030-04-04T15:30:00Z", "timezone": "UTC", "attendees": []string{}},
	}, 201, &soloRun)
	f.user.call("POST", "runs/"+soloRun.ID+"/approve", map[string]string{"hash": soloRun.Hash}, 200, nil)
	f.work()
	var genStatus string
	f.check(f.a.db.QueryRow(t.Context(), `SELECT status FROM tasks WHERE owner=$1 AND id=$2`, f.user.owner, genTask).Scan(&genStatus))
	if genStatus != "in_progress" {
		t.Fatalf("solo work session prematurely changed general task status to %q, want in_progress", genStatus)
	}

	// 2. calendar.create on scheduling task sets status=completed.
	var schedRun struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"task":    schedTask,
		"tool":    "calendar.create",
		"payload": map[string]any{"title": "Review Atlas", "start": "2030-04-05T15:00:00Z", "end": "2030-04-05T15:30:00Z", "timezone": "UTC", "attendees": []string{}},
	}, 201, &schedRun)
	f.user.call("POST", "runs/"+schedRun.ID+"/approve", map[string]string{"hash": schedRun.Hash}, 200, nil)
	f.work()
	var schedStatus string
	f.check(f.a.db.QueryRow(t.Context(), `SELECT status FROM tasks WHERE owner=$1 AND id=$2`, f.user.owner, schedTask).Scan(&schedStatus))
	if schedStatus != "completed" {
		t.Fatalf("scheduling task status=%q, want completed", schedStatus)
	}

	// 3. Failed calendar.delete leaves linked task open.
	var failRun struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"task":    delTask,
		"tool":    "calendar.delete",
		"payload": map[string]any{"title": "Missing event", "start": "2030-04-06T15:00:00Z"},
	}, 201, &failRun)
	f.user.call("POST", "runs/"+failRun.ID+"/approve", map[string]string{"hash": failRun.Hash}, 200, nil)
	f.work()
	var delStatus string
	f.check(f.a.db.QueryRow(t.Context(), `SELECT status FROM tasks WHERE owner=$1 AND id=$2`, f.user.owner, delTask).Scan(&delStatus))
	if delStatus != "open" {
		t.Fatalf("failed action altered open task status to %q", delStatus)
	}

	// 4. Standalone Home run + follow-up "status" lookup reports verified outcome in Home.
	postTurn := f.home(homeInput{Message: "Post update on Atlas issue 12", Thread: "new"})
	if postTurn.Run == "" || postTurn.Thread == nil {
		t.Fatalf("expected standalone Home run proposal: %+v", postTurn)
	}
	var runView struct {
		Hash  string `json:"payload_hash"`
		State string `json:"state"`
	}
	f.user.call("GET", "runs/"+postTurn.Run, nil, 200, &runView)
	f.user.call("POST", "runs/"+postTurn.Run+"/approve", map[string]string{"hash": runView.Hash}, 200, nil)
	f.work()

	statusReply := f.home(homeInput{Message: "Did that run?", Thread: postTurn.Thread.ID})
	if !strings.Contains(statusReply.Answer, "The action status is verified.") || len(statusReply.Items) != 1 || statusReply.Items[0].URL == "" {
		t.Fatalf("expected Home status follow-up to report verified run outcome: %+v", statusReply)
	}

	// 5. Latest action precedence: workflow on Turn 1 followed by standalone run on Turn 2 selects the newer run even when Workflow is passed.
	wfTurn := f.home(homeInput{Message: "Earlier workflow", Thread: "new"})
	if wfTurn.Workflow == "" || wfTurn.Thread == nil {
		t.Fatalf("expected workflow turn: %+v", wfTurn)
	}
	newerRunTurn := f.home(homeInput{Message: "Update quiet timezone", Thread: wfTurn.Thread.ID, Workflow: wfTurn.Workflow})
	if newerRunTurn.Run == "" {
		t.Fatalf("expected newer standalone run turn: %+v", newerRunTurn)
	}
	latestStatus := f.home(homeInput{Message: "Did that run?", Thread: wfTurn.Thread.ID, Workflow: wfTurn.Workflow})
	if !strings.Contains(latestStatus.Answer, "The action status is approval.") {
		t.Fatalf("expected latest standalone run status instead of earlier workflow, got %+v", latestStatus)
	}
}

func TestVerifiedReceiptIngestsAndInvalidatesWithoutDuplicates(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	ctx := t.Context()

	var ghConn string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,credential,account,scopes,config,status)
 VALUES($1,'github',$2,'fixture-gh','repo','{"selected":["org/atlas"]}'::jsonb,'connected') RETURNING id`,
		f.user.owner, f.a.seal([]byte(`{"access":"gh-fixture"}`), f.user.owner+":github")).Scan(&ghConn))
	var calConn string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calConn))

	var calView struct {
		State string
		Ref   string `json:"provider_ref"`
	}
	var calDesc string
	var ghIssueBody string
	var commentID = 901
	var ghCommentBody string
	var wfDeleted bool
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(r, "org/atlas", 1201); res != nil {
			return res, nil
		}
		switch {
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && r.URL.Path == "/repos/org/atlas":
			return respond(200, `{"full_name":"org/atlas","description":"Atlas repo","html_url":"https://github.com/org/atlas","updated_at":"2030-04-01T10:00:00Z"}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && r.URL.Path == "/repos/org/atlas/issues":
			return respond(200, `[{"id":307,"number":7,"state":"open","updated_at":"2030-04-01T10:00:00Z","html_url":"https://github.com/org/atlas/issues/7","title":"Atlas release checklist","body":`+jsonString(ghIssueBody)+`}]`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && (r.URL.Path == "/repos/org/atlas/issues/comments" || r.URL.Path == "/repos/org/atlas/pulls/comments"):
			return respond(200, `[]`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && r.URL.Path == "/repos/org/atlas/commits":
			return respond(200, `[]`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues/7/comments"):
			var reqBody struct{ Body string }
			f.check(json.NewDecoder(r.Body).Decode(&reqBody))
			ghCommentBody = reqBody.Body
			return respond(201, `{"id":901,"updated_at":"2030-04-01T11:00:00Z","html_url":"https://github.com/org/atlas/issues/7#issuecomment-901","issue_url":"https://api.github.com/repos/org/atlas/issues/7","user":{"login":"fixture-gh"},"body":`+jsonString(ghCommentBody)+`}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && r.URL.Path == "/repositories/1201/issues/comments/901":
			_ = commentID
			return respond(200, `{"id":901,"updated_at":"2030-04-01T11:00:00Z","html_url":"https://github.com/org/atlas/issues/7#issuecomment-901","issue_url":"https://api.github.com/repos/org/atlas/issues/7","user":{"login":"fixture-gh"},"body":`+jsonString(ghCommentBody)+`}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues"):
			var reqBody struct{ Title, Body string }
			f.check(json.NewDecoder(r.Body).Decode(&reqBody))
			ghIssueBody = reqBody.Body
			return respond(201, `{"id":307,"number":7,"state":"open","updated_at":"2030-04-01T10:00:00Z","html_url":"https://github.com/org/atlas/issues/7","title":`+jsonString(reqBody.Title)+`,"body":`+jsonString(ghIssueBody)+`}`), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/issues/7"):
			return respond(200, `{"id":307,"number":7,"state":"open","updated_at":"2030-04-01T10:00:00Z","html_url":"https://github.com/org/atlas/issues/7","title":"Atlas release checklist","body":`+jsonString(ghIssueBody)+`}`), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			if strings.Contains(r.URL.RawQuery, "fields=accessRole") {
				return respond(200, `{"accessRole":"owner"}`), nil
			}
			if calView.Ref == "" {
				return respond(200, `{"items":[],"nextSyncToken":"sync-empty"}`), nil
			}
			return respond(200, `{"items":[{"id":`+jsonString(calView.Ref)+`,"status":"confirmed","summary":"Review Atlas","description":"Verify Atlas launch gates.","start":{"dateTime":"2030-04-04T15:00:00Z","timeZone":"UTC"},"end":{"dateTime":"2030-04-04T15:30:00Z","timeZone":"UTC"}}],"nextSyncToken":"sync-cal-1"}`), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
			return f.provider(r)
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodDelete:
			if strings.Contains(r.URL.Path, "evt-wf-404") {
				wfDeleted = true
			} else {
				calDesc = "DELETED"
			}
			return respond(204, ""), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && !strings.Contains(r.URL.Path, "/events?") && strings.Contains(r.URL.Path, "/events/"):
			if strings.Contains(r.URL.RawQuery, "fields=") {
				return respond(200, `{"accessRole":"owner"}`), nil
			}
			eventID := filepath.Base(r.URL.Path)
			if eventID == "evt-wf-404" {
				if wfDeleted {
					return respond(404, `{"error":{"message":"Not Found"}}`), nil
				}
				return respond(200, `{"id":"evt-wf-404","status":"confirmed","summary":"WF Gone Event","start":{"dateTime":"2030-04-06T15:00:00Z","timeZone":"UTC"},"end":{"dateTime":"2030-04-06T15:30:00Z","timeZone":"UTC"}}`), nil
			}
			if calDesc == "DELETED" {
				return respond(200, `{"id":`+jsonString(eventID)+`,"status":"cancelled","htmlLink":"https://calendar.google.com/event?eid=`+eventID+`"}`), nil
			}
			return f.provider(r)
		}
		return f.provider(r)
	})

	// 1. Verified calendar.create ingests into sources + active memories using canonical "primary:<id>".
	var calRun struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.create",
		"payload": map[string]any{"title": "Review Atlas", "body": "Verify Atlas launch gates.", "start": "2030-04-04T15:00:00Z", "end": "2030-04-04T15:30:00Z", "timezone": "UTC"},
	}, 201, &calRun)
	f.user.call("POST", "runs/"+calRun.ID+"/approve", map[string]string{"hash": calRun.Hash}, 200, nil)
	f.work()

	f.user.call("GET", "runs/"+calRun.ID, nil, 200, &calView)
	if calView.State != "verified" || calView.Ref == "" {
		t.Fatalf("expected verified calendar.create run, got %+v", calView)
	}
	var srcCount, activeMemCount int
	calRemote := "primary:" + calView.Ref
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`, f.user.owner, calConn, calRemote).Scan(&srcCount))
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE s.owner=$1 AND s.connection=$2 AND s.remote_id=$3 AND m.invalidated_at IS NULL`, f.user.owner, calConn, calRemote).Scan(&activeMemCount))
	if srcCount != 1 || activeMemCount != 1 {
		t.Fatalf("expected 1 ingested calendar source and 1 active memory, got src=%d mem=%d", srcCount, activeMemCount)
	}

	// Real calendarConnector.sync on unchanged provider data must create zero duplicate sources or memory revisions.
	calConnObj, err := f.a.loadConnection(ctx, f.user.owner, calConn)
	f.check(err)
	calBatch, err := f.a.connector("calendar").sync(ctx, calConnObj, "cal-tok")
	f.check(err)
	cfg, err := f.a.loadSettings(ctx, f.user.owner)
	f.check(err)
	tx, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx.Rollback(ctx)
	for _, s := range calBatch.Sources {
		f.check(ingestSyncedSource(ctx, tx, f.user.owner, calConn, "calendar", calConnObj.Config, cfg, s))
	}
	f.check(tx.Commit(ctx))
	var totalCalMem int
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`, f.user.owner, calConn, calRemote).Scan(&srcCount))
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE s.owner=$1 AND s.connection=$2 AND s.remote_id=$3 AND m.invalidated_at IS NULL`, f.user.owner, calConn, calRemote).Scan(&activeMemCount))
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE s.owner=$1 AND s.connection=$2 AND s.remote_id=$3`, f.user.owner, calConn, calRemote).Scan(&totalCalMem))
	if srcCount != 1 || activeMemCount != 1 || totalCalMem != 1 {
		t.Fatalf("periodic calendar sync duplicated source or memory: src=%d active=%d total=%d", srcCount, activeMemCount, totalCalMem)
	}

	// 2. Verified calendar.delete (cancelled status) updates the same source and invalidates the old derived assertion.
	var delRun struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "calendar.delete",
		"payload": map[string]any{"calendar": "primary", "eventId": calView.Ref, "title": "Review Atlas"},
	}, 201, &delRun)
	f.user.call("POST", "runs/"+delRun.ID+"/approve", map[string]string{"hash": delRun.Hash}, 200, nil)
	f.work()
	var cancelledTitle string
	var invalidatedCount int
	f.check(f.a.db.QueryRow(ctx, `SELECT title FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`, f.user.owner, calConn, calRemote).Scan(&cancelledTitle))
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE s.owner=$1 AND s.connection=$2 AND s.remote_id=$3 AND m.invalidated_at IS NOT NULL AND m.superseded_by IS NOT NULL`, f.user.owner, calConn, calRemote).Scan(&invalidatedCount))
	if cancelledTitle != "Cancelled calendar event" || invalidatedCount != 1 {
		t.Fatalf("expected cancelled calendar source + invalidated prior memory, got title=%q invalidated=%d", cancelledTitle, invalidatedCount)
	}

	// 3. Verified github.issue ingests canonical "org/atlas#7" with real updated_at, deduplicates on unchanged connector sync, and supersedes on revision.
	var ghRun struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "github.issue",
		"payload": map[string]any{"repository": "org/atlas", "title": "Atlas release checklist", "body": "We decided to cut v1 on Friday."},
	}, 201, &ghRun)
	f.user.call("POST", "runs/"+ghRun.ID+"/approve", map[string]string{"hash": ghRun.Hash}, 200, nil)
	f.work()

	var ghSrcCount, ghTotalMem int
	var ghOccurred time.Time
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*), min(occurred_at) FROM sources WHERE owner=$1 AND connection=$2 AND remote_id='org/atlas#7'`, f.user.owner, ghConn).Scan(&ghSrcCount, &ghOccurred))
	if ghSrcCount != 1 || ghOccurred.UTC().Format(time.RFC3339) != "2030-04-01T10:00:00Z" {
		t.Fatalf("expected 1 ingested github issue with updated_at 2030-04-01T10:00:00Z, got count=%d at=%s", ghSrcCount, ghOccurred.UTC().Format(time.RFC3339))
	}
	ghConnObj, err := f.a.loadConnection(ctx, f.user.owner, ghConn)
	f.check(err)
	ghBatch, err := f.a.connector("github").sync(ctx, ghConnObj, "gh-tok")
	f.check(err)
	tx2, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx2.Rollback(ctx)
	for _, s := range ghBatch.Sources {
		f.check(ingestSyncedSource(ctx, tx2, f.user.owner, ghConn, "github", ghConnObj.Config, cfg, s))
	}
	f.check(tx2.Commit(ctx))
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE s.owner=$1 AND s.connection=$2 AND s.remote_id='org/atlas#7'`, f.user.owner, ghConn).Scan(&ghTotalMem))
	if ghTotalMem != 1 {
		t.Fatalf("unchanged periodic github sync duplicated memory rows: %d", ghTotalMem)
	}

	ghIssueBody = "We decided to cut v2 next Tuesday."
	ghBatch2, err := f.a.connector("github").sync(ctx, ghConnObj, "gh-tok")
	f.check(err)
	tx3, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx3.Rollback(ctx)
	for _, s := range ghBatch2.Sources {
		f.check(ingestSyncedSource(ctx, tx3, f.user.owner, ghConn, "github", ghConnObj.Config, cfg, s))
	}
	f.check(tx3.Commit(ctx))
	var activeStmt string
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*), coalesce(max(m.statement) FILTER (WHERE m.invalidated_at IS NULL),'')
 FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE s.owner=$1 AND s.connection=$2 AND s.remote_id='org/atlas#7'`, f.user.owner, ghConn).Scan(&srcCount, &activeStmt))
	if !strings.Contains(activeStmt, "v2 next Tuesday") || strings.Contains(activeStmt, "v1 on Friday") {
		t.Fatalf("expected updated issue revision to supersede old assertion, got %q (count=%d)", activeStmt, srcCount)
	}

	// 4. Connection exclusions block verified receipt ingestion into sources and memories.
	_, err = f.a.db.Exec(ctx, `UPDATE connections SET config='{"selected":["org/atlas"],"exclude":["confidential-term"]}'::jsonb WHERE owner=$1 AND id=$2`, f.user.owner, ghConn)
	f.check(err)
	var commentRun struct{ ID, Hash string }
	f.user.call("POST", "runs", map[string]any{
		"tool":    "github.comment",
		"payload": map[string]any{"repository": "org/atlas", "number": "7", "body": "We decided confidential-term stays private."},
	}, 201, &commentRun)
	f.user.call("POST", "runs/"+commentRun.ID+"/approve", map[string]string{"hash": commentRun.Hash}, 200, nil)
	f.work()
	var commentView struct{ State string }
	f.user.call("GET", "runs/"+commentRun.ID, nil, 200, &commentView)
	var excludedSrc int
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM sources WHERE owner=$1 AND connection=$2 AND remote_id='org/atlas:/issues/comments:901'`, f.user.owner, ghConn).Scan(&excludedSrc))
	if commentView.State != "verified" || excludedSrc != 0 {
		t.Fatalf("expected verified excluded comment not to ingest into sources, got state=%s count=%d", commentView.State, excludedSrc)
	}

	// 5. Multi-step workflow deleting its own bound Calendar source on 404 preserves a tombstone & lets subsequent steps run.
	tx4, err := f.a.db.Begin(ctx)
	f.check(err)
	defer tx4.Rollback(ctx)
	goneAt, _ := time.Parse(time.RFC3339, "2030-04-06T15:00:00Z")
	f.check(ingest(ctx, tx4, f.user.owner, calConn, "calendar", "UTC", source{
		ID: "primary:evt-wf-404", Kind: "event", Title: "WF Gone Event", Body: "Cancel then archive.", At: goneAt,
		Meta: metadata{Calendar: "primary", State: "confirmed", Start: "2030-04-06T15:00:00Z", End: "2030-04-06T15:30:00Z"},
	}))
	f.check(tx4.Commit(ctx))
	var wfSourceID string
	f.check(f.a.db.QueryRow(ctx, `SELECT id FROM sources WHERE owner=$1 AND connection=$2 AND remote_id='primary:evt-wf-404'`, f.user.owner, calConn).Scan(&wfSourceID))
	wfPlan := f.request(workflowInput{
		Goal:   "Cancel event and record local note",
		Source: wfSourceID,
		Steps: []workflowStepInput{
			{Tool: "calendar.delete", Payload: action{Calendar: "primary", EventID: "evt-wf-404", Title: "WF Gone Event"}},
			documentStep("file.create", "work/cancel-note.md", "Cancelled evt-wf-404."),
		},
	})
	f.decide(wfPlan, "approve", 200)
	f.work()
	f.work()
	f.load(wfPlan, "completed", "verified", "verified")
	var goneTitle string
	var goneInvalidated int
	f.check(f.a.db.QueryRow(ctx, `SELECT title FROM sources WHERE owner=$1 AND id=$2`, f.user.owner, wfSourceID).Scan(&goneTitle))
	f.check(f.a.db.QueryRow(ctx, `SELECT count(*) FROM memories WHERE owner=$1 AND source=$2 AND invalidated_at IS NOT NULL AND superseded_by IS NOT NULL`, f.user.owner, wfSourceID).Scan(&goneInvalidated))
	if goneTitle != "Cancelled calendar event" || goneInvalidated != 1 {
		t.Fatalf("expected 404 deletion tombstone + invalidated memory, got title=%q invalidated=%d", goneTitle, goneInvalidated)
	}
}

func TestProactiveConflictWorkflowChecksRelatedAfterReceiptMutation(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mutateRelated bool
	}{
		{"unchanged", false},
		{"mutated", true},
	} {
		mutateRelated := tc.mutateRelated
		t.Run(tc.name, func(t *testing.T) {
			f := newPersonalFixture(t)
			f.deferProviderSync()
			ctx := t.Context()

			var calConn string
			f.check(f.a.db.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='calendar'`, f.user.owner).Scan(&calConn))
			var wfDeleted bool
			f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com" {
					if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "evt-primary") {
						wfDeleted = true
						return respond(204, ""), nil
					}
					if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "fields=accessRole") {
						return respond(200, `{"accessRole":"owner"}`), nil
					}
					if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/events/evt-primary") {
						if wfDeleted {
							return respond(404, `{"error":{"message":"Not Found"}}`), nil
						}
						return respond(200, `{"id":"evt-primary","status":"confirmed","summary":"Primary Event","start":{"dateTime":"2030-04-06T15:00:00Z","timeZone":"UTC"},"end":{"dateTime":"2030-04-06T15:30:00Z","timeZone":"UTC"}}`), nil
					}
				}
				return f.provider(r)
			})

			at := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
			tx, err := f.a.db.Begin(ctx)
			f.check(err)
			defer tx.Rollback(ctx)
			f.check(ingest(ctx, tx, f.user.owner, calConn, "calendar", "UTC", source{
				ID: "primary:evt-primary", Kind: "event", Title: "Primary Event", Body: "Primary conflict.", At: at,
				Meta: metadata{Calendar: "primary", State: "confirmed", Start: at.Format(time.RFC3339), End: at.Add(30 * time.Minute).Format(time.RFC3339)},
			}))
			f.check(ingest(ctx, tx, f.user.owner, calConn, "calendar", "UTC", source{
				ID: "primary:evt-related", Kind: "event", Title: "Related Event", Body: "Other event.", At: at,
				Meta: metadata{Calendar: "primary", State: "confirmed", Start: at.Format(time.RFC3339), End: at.Add(30 * time.Minute).Format(time.RFC3339)},
			}))
			f.check(tx.Commit(ctx))

			var srcID, srcHash, relID, relHash string
			f.check(f.a.db.QueryRow(ctx, `SELECT id, content_hash FROM sources WHERE owner=$1 AND connection=$2 AND remote_id='primary:evt-primary'`, f.user.owner, calConn).Scan(&srcID, &srcHash))
			f.check(f.a.db.QueryRow(ctx, `SELECT id, content_hash FROM sources WHERE owner=$1 AND connection=$2 AND remote_id='primary:evt-related'`, f.user.owner, calConn).Scan(&relID, &relHash))

			wfPlan := f.request(workflowInput{
				Goal:   "Resolve calendar conflict",
				Source: srcID,
				Steps: []workflowStepInput{
					{Tool: "calendar.delete", Payload: action{Calendar: "primary", EventID: "evt-primary", Title: "Primary Event"}},
					documentStep("file.create", "work/conflict-resolved.md", "Resolved conflict."),
				},
			})
			_, err = f.a.db.Exec(ctx, `INSERT INTO proactive_monitor(owner, config)
 VALUES($1, '{"enabled":true,"confidence":1,"sources":["calendar","files","gmail","github","tasks"]}'::jsonb)
 ON CONFLICT(owner) DO UPDATE SET config=excluded.config`, f.user.owner)
			f.check(err)
			_, err = f.a.db.Exec(ctx, `INSERT INTO proactive_suggestions(owner, key, provider, source, related, source_hash, related_hash, reason, confidence, due_at, observed_at, workflow)
 VALUES($1, 'cal-conflict-1', 'calendar', $2::uuid, $3::uuid, $4, $5, 'calendar_conflict', 80, $6, now(), $7::uuid)`,
				f.user.owner, srcID, relID, srcHash, relHash, at, wfPlan.ID)
			f.check(err)

			f.decide(wfPlan, "approve", 200)
			f.work()
			if mutateRelated {
				_, err = f.a.db.Exec(ctx, `UPDATE sources SET suppressed=true WHERE owner=$1 AND id=$2::uuid`, f.user.owner, relID)
				f.check(err)
				f.work()
				f.load(wfPlan, "partially_completed", "verified", "failed")
				return
			}
			f.work()
			f.load(wfPlan, "completed", "verified", "verified")
		})
	}
}

func TestHomeSupportsCalendarUpdateAndIssueUpdateAndRejectsUnsupported(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	ctx := t.Context()

	_, err := f.a.db.Exec(ctx, `INSERT INTO connections(owner,provider,credential,account,scopes,config,status)
 VALUES($1,'github',$2,'fixture-gh','repo','{"selected":["org/atlas"]}'::jsonb,'connected')`,
		f.user.owner, f.a.seal([]byte(`{"access":"gh-fixture"}`), f.user.owner+":github"))
	f.check(err)

	start := time.Date(2030, 5, 2, 15, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	newStart := start.Add(time.Hour)
	eventState := map[string]any{
		"id": "evt-home-upd", "status": "confirmed", "summary": "Atlas Sync",
		"description": "Weekly check", "htmlLink": "https://calendar.google.com/event?eid=evt-home-upd",
		"start": map[string]string{"dateTime": start.Format(time.RFC3339), "timeZone": "UTC"},
		"end":   map[string]string{"dateTime": end.Format(time.RFC3339), "timeZone": "UTC"},
	}
	modelCalls := 0
	f.a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if res := githubRepositoryFixture(r, "org/atlas", 1201); res != nil {
			return res, nil
		}
		switch {
		case r.URL.Host == "localhost:11434" && r.URL.Path == "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case r.URL.Host == "localhost:11434" && r.URL.Path == "/api/show":
			return respond(200, `{}`), nil
		case r.URL.Host == "localhost:11434" && r.URL.Path == "/api/chat":
			modelCalls++
			switch modelCalls {
			case 1:
				return homeModelResponse(`{"use":"plan","steps":[{"tool":"calendar.update","payload":{"title":"Atlas Sync","start":` + jsonString(newStart.Format(time.RFC3339)) + `,"timezone":"UTC"}},{"tool":"github.issue.update","payload":{"repository":"org/atlas","number":"7","status":"closed"}}]}`), nil
			default:
				return homeModelResponse(`{"use":"answer","text":"Deleting local files on disk is not supported."}`), nil
			}
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/freeBusy"):
			return respond(200, `{"calendars":{"owner@example.test":{"busy":[]}}}`), nil
		case (r.URL.Host == "www.googleapis.com" || r.URL.Host == "calendar.googleapis.com") && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			raw, _ := json.Marshal(map[string]any{"items": []any{eventState}})
			return respond(200, string(raw)), nil
		case r.URL.Host == "api.github.com" && r.Method == http.MethodGet && r.URL.Path == "/repositories/1201/issues/7":
			return respond(200, `{"id":77,"number":7,"state":"open","title":"Release blockers","body":"Track launch blockers.","html_url":"https://github.com/org/atlas/issues/7"}`), nil
		}
		return f.provider(r)
	})

	reply := f.home(homeInput{Message: "Move Atlas Sync to 16:00 UTC and close org/atlas #7", Thread: "new"})
	if reply.Workflow == "" {
		t.Fatalf("expected prepared workflow from Home plan, got %+v", reply)
	}
	unsupported := f.home(homeInput{Message: "Delete the local notes/old.md file from disk", Thread: "new"})
	if unsupported.Workflow != "" || unsupported.Run != "" || !strings.Contains(unsupported.Answer, "not supported") {
		t.Fatalf("expected Home to refuse unsupported action cleanly, got %+v", unsupported)
	}
}

func TestFindForgetCandidatesHonorsExcludedProjectLink(t *testing.T) {
	f := newPersonalFixture(t)
	ctx := t.Context()

	var projectID, srcExcluded, srcConfirmed string
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'project','atlas','Atlas') RETURNING id`, f.user.owner).Scan(&projectID))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'note-excluded','user_note','Atlas chart preference','Prefer monochrome charts','',now(),'{"Role":"user"}','h1') RETURNING id`, f.user.owner, f.files).Scan(&srcExcluded))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'note-confirmed','user_note','Atlas font preference','Prefer serif typography','',now(),'{"Role":"user"}','h2') RETURNING id`, f.user.owner, f.files).Scan(&srcConfirmed))
	for _, src := range []struct {
		id, stmt, hash string
	}{
		{srcExcluded, "Prefer monochrome charts", "h1"},
		{srcConfirmed, "Prefer serif typography", "h2"},
	} {
		_, err := f.a.db.Exec(ctx, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash,fact_key)
 VALUES($1,$2,'preference',$3,'user',1,'test',$4,$4)`, f.user.owner, src.id, src.stmt, src.hash)
		f.check(err)
	}
	for _, link := range []struct{ src, rel string }{
		{srcExcluded, "references"},
		{srcExcluded, "excluded"},
		{srcConfirmed, "confirmed"},
		{srcConfirmed, "excluded"},
	} {
		_, err := f.a.db.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,$4)`, f.user.owner, link.src, projectID, link.rel)
		f.check(err)
	}

	excludedHits, err := f.a.findForgetCandidates(ctx, f.user.owner, "monochrome charts", projectID)
	f.check(err)
	if len(excludedHits) != 0 {
		t.Fatalf("expected references+excluded source to stay hidden for project, got %+v", excludedHits)
	}
	confirmedHits, err := f.a.findForgetCandidates(ctx, f.user.owner, "serif typography", projectID)
	f.check(err)
	if len(confirmedHits) != 1 || confirmedHits[0].Statement != "Prefer serif typography" {
		t.Fatalf("expected confirmed link to override excluded row, got %+v", confirmedHits)
	}
}
