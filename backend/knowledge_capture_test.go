//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestKnowledgeCaptureNoteLifecycleAndProvenance(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	ctx := t.Context()

	// 1. Capture a personal preference (backward-compatible payload) and a project-scoped authored note & decision.
	var pref, note, dupNote, dec struct {
		ID         string `json:"id"`
		Source     string `json:"source"`
		SourceTitle string `json:"source_title"`
		URL        string `json:"url"`
		Statement  string `json:"statement"`
		Category   string `json:"category"`
		Provenance string `json:"provenance"`
	}
	f.user.call("POST", "memory", map[string]string{
		"statement": "I prefer concise morning briefs before 9am.",
	}, 200, &pref)
	if pref.ID == "" || pref.Source == "" || pref.URL != "/?view=memory&source="+pref.Source || pref.Category != "preference" || pref.Provenance != "user" {
		t.Fatalf("unexpected preference capture payload: %+v", pref)
	}

	f.user.call("POST", "memory", map[string]string{
		"kind":      "note",
		"title":     "Atlas Deploy Freeze",
		"project":   "Atlas",
		"statement": "Atlas deploy freeze starts December 20.",
	}, 200, &note)
	if note.ID == "" || note.Source == "" || note.SourceTitle != "Atlas Deploy Freeze" || note.Category != "semantic" || note.Provenance != "user" {
		t.Fatalf("unexpected note capture payload: %+v", note)
	}

	// Identical capture for the same project deduplicates instead of creating a duplicate memory/source.
	f.user.call("POST", "memory", map[string]string{
		"kind":      "note",
		"title":     "Atlas Deploy Freeze",
		"project":   "Atlas",
		"statement": "Atlas deploy freeze starts December 20.",
	}, 200, &dupNote)
	if dupNote.ID != note.ID || dupNote.Source != note.Source {
		t.Fatalf("expected deduplicated capture, got %+v vs %+v", dupNote, note)
	}

	const decisionStatement = "We decided to use PostgreSQL 17 for the database."
	var plainDecisionNote struct{ ID string }
	f.user.call("POST", "memory", map[string]string{
		"kind": "note", "project": "Atlas", "statement": decisionStatement,
	}, 200, &plainDecisionNote)
	decisionInput := map[string]string{"kind": "decision", "project": "Atlas", "statement": decisionStatement}
	f.user.call("POST", "memory", decisionInput, 200, &dec)
	var repeatedDecision struct{ ID string }
	f.user.call("POST", "memory", decisionInput, 200, &repeatedDecision)
	var decisions []struct{ ID, Statement string }
	f.user.call("GET", "memory?view=decisions", nil, 200, &decisions)
	if dec.ID == "" || dec.Source == "" || dec.ID == plainDecisionNote.ID || dec.ID != repeatedDecision.ID ||
		len(decisions) != 1 || decisions[0].ID != dec.ID || decisions[0].Statement != decisionStatement {
		t.Fatalf("expected a distinct, deduplicated project decision: capture=%+v, list=%+v", dec, decisions)
	}

	// Continuum's internal connection stays hidden from external Settings -> Connections.
	var conns []struct {
		Provider string `json:"provider"`
	}
	f.user.call("GET", "connections", nil, 200, &conns)
	for _, c := range conns {
		if c.Provider == "continuum" {
			t.Fatalf("internal continuum connection leaked into connections list: %+v", conns)
		}
	}

	// 2. Authored note is searchable and cited with its origin URL without a spurious "User correction:" prefix.
	var found evaluatedSearch
	f.user.call("POST", "memory/search", map[string]string{"question": "When does the Atlas deploy freeze start?"}, 200, &found)
	if found.Status != "supported" || !strings.Contains(found.Answer, "December 20") || len(found.Citations) == 0 ||
		found.Citations[0].ID != note.Source || found.Citations[0].URL != "/?view=memory&source="+note.Source {
		t.Fatalf("authored note missing from cited search: %+v", found)
	}
	if strings.Contains(found.Citations[0].Body, "User correction:") {
		t.Fatalf("uncorected note should not carry User correction prefix: %q", found.Citations[0].Body)
	}

	var detail struct {
		Title    string   `json:"title"`
		Projects []string `json:"projects"`
		Metadata struct {
			Origin string `json:"Origin"`
			Role   string `json:"Role"`
		} `json:"metadata"`
	}
	f.user.call("GET", "sources/"+note.Source, nil, 200, &detail)
	if detail.Metadata.Origin != "manual" || detail.Metadata.Role != "user" || len(detail.Projects) != 1 || detail.Projects[0] != "Atlas" {
		t.Fatalf("unexpected source origin/project detail: %+v", detail)
	}

	// 3. Project-scoped coding agent sees Atlas notes/decisions, never personal unlinked preferences.
	var atlasID string
	f.check(f.a.db.QueryRow(ctx, `SELECT id::text FROM entities WHERE owner=$1 AND lower(name)='atlas'`, f.user.owner).Scan(&atlasID))
	var grant struct{ Token string }
	f.user.call("POST", "projects/"+atlasID+"/agent-grants/codex", nil, 201, &grant)
	req := httptest.NewRequest(http.MethodGet, "/api/agent-memory?view=context&project="+atlasID, nil)
	req.Header.Set("Authorization", "Bearer "+grant.Token)
	rec := httptest.NewRecorder()
	f.a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("agent-memory returned %d: %s", rec.Code, rec.Body.String())
	}
	var agentCtx struct {
		Memories []struct {
			Statement string `json:"statement"`
		} `json:"memories"`
	}
	f.check(json.NewDecoder(rec.Body).Decode(&agentCtx))
	var sawAtlasNote, sawPersonalPref bool
	for _, m := range agentCtx.Memories {
		if strings.Contains(m.Statement, "December 20") {
			sawAtlasNote = true
		}
		if strings.Contains(m.Statement, "morning briefs") {
			sawPersonalPref = true
		}
	}
	if !sawAtlasNote || sawPersonalPref {
		t.Fatalf("agent memory isolation mismatch: sawAtlasNote=%v sawPersonalPref=%v", sawAtlasNote, sawPersonalPref)
	}

	// 4. Correcting the note updates search evidence and hides the superseded text.
	var corrected struct {
		ID        string `json:"id"`
		Statement string `json:"statement"`
	}
	f.user.call("PATCH", "memory/"+note.ID, map[string]string{
		"statement": "Atlas deploy freeze starts January 5.",
	}, 200, &corrected)
	f.user.call("POST", "memory/search", map[string]string{"question": "When does the Atlas deploy freeze start?"}, 200, &found)
	if found.Status != "supported" || !strings.Contains(found.Answer, "January 5") || strings.Contains(found.Answer, "December 20") {
		t.Fatalf("corrected note did not update search answer: %+v", found)
	}

	type agentMatch struct {
		ID            string
		Excerpt       string
		MatchedMemory string `json:"matched_memory"`
	}
	agentSearch := func(query string) []agentMatch {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/agent-memory?view=search&project="+atlasID+"&q="+url.QueryEscape(query), nil)
		req.Header.Set("Authorization", "Bearer "+grant.Token)
		rec := httptest.NewRecorder()
		f.a.routes().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("agent search returned %d: %s", rec.Code, rec.Body.String())
		}
		var result struct{ Matches []agentMatch }
		f.check(json.NewDecoder(rec.Body).Decode(&result))
		return result.Matches
	}
	if old := agentSearch("December 20"); len(old) != 0 {
		t.Fatalf("superseded text still matched agent search: %+v", old)
	}
	for _, query := range []string{"January 5", "deploy freeze"} {
		matches := agentSearch(query)
		if len(matches) != 1 || matches[0].ID != note.Source || matches[0].Excerpt != corrected.Statement ||
			matches[0].MatchedMemory != corrected.Statement {
			t.Fatalf("agent search for %q did not return the current saved note: %+v", query, matches)
		}
	}

	plan, err := f.a.planningEvidence(ctx, f.user.owner, "Draft the Atlas deployment update")
	f.check(err)
	if !strings.Contains(string(plan), "January 5") || strings.Contains(string(plan), "December 20") {
		t.Fatalf("planning did not use the current note: %s", plan)
	}

	f.user.call("POST", "memory", map[string]string{
		"kind": "note", "project": "Atlas", "statement": "Atlas deploy freeze starts  January 5.",
	}, 200, &dupNote)
	if dupNote.ID != corrected.ID || dupNote.Source != note.Source {
		t.Fatalf("expected capture to deduplicate against the corrected note, got %+v", dupNote)
	}

	var recaptured struct{ ID, Source, Statement string }
	f.user.call("POST", "memory", map[string]string{
		"kind": "note", "project": "Atlas", "statement": note.Statement,
	}, 200, &recaptured)
	if recaptured.ID == "" || recaptured.ID == corrected.ID || recaptured.Source == note.Source ||
		recaptured.Statement != note.Statement {
		t.Fatalf("recapturing the original statement should create a new note, got %+v", recaptured)
	}
	f.user.call("DELETE", "memory/"+recaptured.ID, nil, 200, nil)

	// 5. Deleting the memory also suppresses and blanks its synthetic user_note source.
	f.user.call("DELETE", "memory/"+corrected.ID, nil, 200, nil)
	f.user.call("POST", "memory/search", map[string]string{"question": "When does the Atlas deploy freeze start?"}, 200, &found)
	if strings.Contains(found.Answer, "January 5") || strings.Contains(found.Answer, "December 20") || len(found.Results) != 0 {
		t.Fatalf("deleted note still appeared in search: %+v", found)
	}
	f.user.call("GET", "sources/"+note.Source, nil, 404, nil)

	// 6. Retention pruning preserves aged user_note sources while pruning aged external mail sources.
	var mailConn, oldMailID string
	f.check(f.a.db.QueryRow(ctx, `SELECT id::text FROM connections WHERE owner=$1 AND provider='gmail'`, f.user.owner).Scan(&mailConn))
	f.check(f.a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'old-mail','mail','Old Mail','Old message','',now()-interval '400 days','{}','h-old-mail') RETURNING id::text`, f.user.owner, mailConn).Scan(&oldMailID))
	_, err = f.a.db.Exec(ctx, `UPDATE sources SET occurred_at=now()-interval '400 days' WHERE owner=$1 AND id=$2`, f.user.owner, pref.Source)
	f.check(err)
	f.check(f.a.enforceRetention(ctx, job{owner: f.user.owner}))
	var prefExists, mailExists bool
	f.check(f.a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=$2 AND NOT suppressed)`, f.user.owner, pref.Source).Scan(&prefExists))
	f.check(f.a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=$2)`, f.user.owner, oldMailID).Scan(&mailExists))
	if !prefExists || mailExists {
		t.Fatalf("retention violated user_note preservation: prefExists=%v mailExists=%v", prefExists, mailExists)
	}

	seen := map[string]bool{}
	for _, statement := range []string{"Use C++ for Atlas.", "Use C# for Atlas.", "Use ABC for Atlas.", "Use abc for Atlas."} {
		var saved struct{ ID, Statement string }
		f.user.call("POST", "memory", map[string]string{
			"kind": "note", "project": "Atlas", "statement": statement,
		}, 200, &saved)
		if saved.ID == "" || seen[saved.ID] || saved.Statement != statement {
			t.Fatalf("expected distinct capture for %q, got %+v", statement, saved)
		}
		seen[saved.ID] = true
	}
}

func TestHomeRememberForgetAndTurnPromotion(t *testing.T) {
	f := newPersonalFixture(t)
	f.deferProviderSync()
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	assistantReplyText := "Also, we decided to migrate Atlas to MongoDB. " + strings.Repeat("資料", 600)
	var step int
	var lastCapabilities map[string]any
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
			step++
			var req struct {
				Messages []struct{ Content string }
			}
			f.check(json.NewDecoder(r.Body).Decode(&req))
			msg := req.Messages[len(req.Messages)-1].Content
			if start := strings.Index(msg, "{"); start >= 0 {
				if end := strings.Index(msg, "\n\nLatest user request:"); end > start {
					var payload struct {
						Capabilities map[string]any `json:"capabilities"`
					}
					if json.Unmarshal([]byte(msg[start:end]), &payload) == nil {
						lastCapabilities = payload.Capabilities
					}
				}
			}
			switch step {
			case 1:
				return homeModelResponse(`{"use":"remember","text":"I prefer morning meetings before 11am.","category":"preference"}`), nil
			case 2:
				return homeModelResponse(`{"use":"search","query":"morning meetings"}`), nil
			case 3:
				var payload struct {
					ToolResults []struct {
						Result struct {
							Results []struct{ ID string } `json:"results"`
						} `json:"result"`
					} `json:"toolResults"`
				}
				start := strings.Index(msg, "{")
				end := strings.Index(msg, "\n\nLatest user request:")
				_ = json.Unmarshal([]byte(msg[start:end]), &payload)
				srcID := ""
				if len(payload.ToolResults) > 0 && len(payload.ToolResults[0].Result.Results) > 0 {
					srcID = payload.ToolResults[0].Result.Results[0].ID
				}
				return homeModelResponse(fmt.Sprintf(`{"use":"answer","text":"You prefer morning meetings before 11am.","sources":[%q]}`, srcID)), nil
			case 4:
				return homeModelResponse(`{"use":"remember","text":"We chose Go for the Atlas backend.","project":"Atlas","category":"decision"}`), nil
			case 5:
				return homeModelResponse(`{"use":"forget","query":"morning meetings"}`), nil
			case 6:
				return homeModelResponse(`{"use":"forget","query":"meetings"}`), nil
			case 7:
				// Model attempts unprompted remember on a read-only question; server guard must reject and recover.
				return homeModelResponse(`{"use":"remember","text":"Should not be saved"}`), nil
			case 8:
				return homeModelResponse(`{"use":"answer","text":"I did not save anything."}`), nil
			case 9:
				return homeModelResponse(fmt.Sprintf(`{"use":"answer","text":%q}`, assistantReplyText)), nil
			default:
				return homeModelResponse(`{"use":"answer","text":"Done."}`), nil
			}
		default:
			return nil, nil
		}
	})

	callHome := func(in homeInput) homeReply {
		t.Helper()
		var out homeReply
		f.user.call("POST", "assistant/turn", in, 200, &out)
		return out
	}

	// 1. Explicit remember via Home persists user_note + citation.
	r1 := callHome(homeInput{Thread: "new", Message: "Remember that I prefer morning meetings before 11am."})
	if len(r1.Citations) != 1 || r1.Citations[0].Kind != "user_note" || !strings.Contains(r1.Answer, "morning meetings") {
		t.Fatalf("expected remembered note citation in Home reply: %+v", r1)
	}
	if _, hasRemember := lastCapabilities["remember"]; !hasRemember {
		t.Fatal("expected remember capability in local Home registry")
	}
	if _, hasForget := lastCapabilities["forget"]; !hasForget {
		t.Fatal("expected forget capability in local Home registry")
	}

	// 2. Fresh thread recalls the remembered preference with origin citation.
	r2 := callHome(homeInput{Thread: "new", Message: "What did I ask you to remember about morning meetings?"})
	if len(r2.Citations) != 1 || r2.Citations[0].ID != r1.Citations[0].ID || !strings.Contains(r2.Answer, "morning meetings") {
		t.Fatalf("fresh Home thread failed to cite remembered fact: %+v", r2)
	}

	// 3. Remember a project decision for Atlas before the project has any evidence.
	var atlasExists bool
	f.check(f.a.db.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM entities WHERE owner=$1 AND identifier='atlas')`,
		f.user.owner).Scan(&atlasExists))
	if atlasExists {
		t.Fatal("expected Atlas to be new to Memory")
	}
	r3 := callHome(homeInput{Thread: "new", Message: "Remember for Atlas that we chose Go for the backend."})
	if len(r3.Citations) != 1 || !strings.HasPrefix(r3.Answer, "Saved to Memory for Atlas:") {
		t.Fatalf("expected Atlas-scoped remember reply: %+v", r3)
	}
	var atlasID string
	f.check(f.a.db.QueryRow(t.Context(), `SELECT e.id::text FROM entities e JOIN source_entities se ON (se.owner,se.entity)=(e.owner,e.id)
 WHERE e.owner=$1 AND e.identifier='atlas' AND se.source=$2::uuid AND se.relationship='confirmed'`,
		f.user.owner, r3.Citations[0].ID).Scan(&atlasID))

	// 4. Forget flow requires confirmation: "No" keeps memory, "Yes" removes memory and source.
	r4 := callHome(homeInput{Thread: "new", Message: "Forget my preference about morning meetings."})
	if !r4.Question || r4.Forget == nil || !strings.Contains(r4.Forget.Statement, "morning meetings") {
		t.Fatalf("expected forget confirmation target, got %+v", r4)
	}
	declined := callHome(homeInput{Thread: r4.Thread.ID, ReplyTo: r4.TurnID, Message: "No, keep it"})
	if !strings.Contains(declined.Answer, "Kept") {
		t.Fatalf("expected keep confirmation, got %+v", declined)
	}

	// Add a second meeting note so ambiguous forget asks to clarify instead of deleting.
	f.user.call("POST", "memory", map[string]string{
		"kind":      "note",
		"statement": "Afternoon meetings are reserved for design reviews.",
	}, 200, nil)
	ambiguousForget := callHome(homeInput{Thread: "new", Message: "Forget my note about meetings"})
	if !ambiguousForget.Question || ambiguousForget.Forget != nil || !strings.Contains(ambiguousForget.Answer, "multiple") {
		t.Fatalf("expected ambiguous forget clarification without target deletion: %+v", ambiguousForget)
	}

	firstChoice := callHome(homeInput{Thread: ambiguousForget.Thread.ID, ReplyTo: ambiguousForget.TurnID, Message: "the first one"})
	if !firstChoice.Question || firstChoice.Forget == nil ||
		firstChoice.Forget.Statement != "Afternoon meetings are reserved for design reviews." {
		t.Fatalf("expected a confirmation for the first displayed match, got %+v", firstChoice)
	}
	morningChoice := callHome(homeInput{
		Thread: ambiguousForget.Thread.ID, ReplyTo: ambiguousForget.TurnID, Message: "“" + r4.Forget.Statement + "”",
	})
	if !morningChoice.Question || morningChoice.Forget == nil || morningChoice.Forget.ID != r4.Forget.ID {
		t.Fatalf("expected the quoted statement to select the morning memory, got %+v", morningChoice)
	}
	var active int
	f.check(f.a.db.QueryRow(t.Context(), `SELECT count(*) FROM memories WHERE owner=$1 AND id IN($2,$3) AND invalidated_at IS NULL`,
		f.user.owner, firstChoice.Forget.ID, morningChoice.Forget.ID).Scan(&active))
	if active != 2 {
		t.Fatalf("expected both memories to remain until confirmation, found %d", active)
	}

	// Confirm forgetting only the selected memory.
	confirmed := callHome(homeInput{Thread: morningChoice.Thread.ID, ReplyTo: morningChoice.TurnID, Message: "Yes"})
	if !strings.Contains(confirmed.Answer, "Forgot") {
		t.Fatalf("expected forget completion reply, got %+v", confirmed)
	}
	var searchAfterForget evaluatedSearch
	f.user.call("POST", "memory/search", map[string]string{"question": "morning meetings"}, 200, &searchAfterForget)
	if strings.Contains(searchAfterForget.Answer, "before 11am") {
		t.Fatalf("forgotten memory resurfaced in search: %+v", searchAfterForget)
	}

	// 5. Guard blocks unprompted remember on plain question.
	rGuard := callHome(homeInput{Thread: "new", Message: "What is on my schedule?"})
	if len(rGuard.Citations) != 0 || !strings.Contains(rGuard.Answer, "did not save") {
		t.Fatalf("expected unprompted remember guard recovery, got %+v", rGuard)
	}

	// 6. Conversation-to-memory promotion & unconfirmed assistant claim isolation.
	chatTurn := callHome(homeInput{Thread: "new", Project: atlasID, Message: "Atlas beta ships this Friday."})
	if chatTurn.Thread.Project == "" {
		t.Fatal("expected a project-scoped thread")
	}
	// Before promotion, Home turn is not searchable in Memory.
	var beforePromote evaluatedSearch
	f.user.call("POST", "memory/search", map[string]string{"question": "When does Atlas beta ship?"}, 200, &beforePromote)
	if strings.Contains(beforePromote.Answer, "Friday") {
		t.Fatalf("unpromoted Home turn should not enter Memory automatically: %+v", beforePromote)
	}

	// Promote turn with includeAssistant=true and kind=decision.
	var promoted struct {
		ID              string `json:"id"`
		Source          string `json:"source"`
		URL             string `json:"url"`
		Provenance      string `json:"provenance"`
		AssistantMemory struct {
			ID         string  `json:"id"`
			Source     string  `json:"source"`
			Provenance string  `json:"provenance"`
			Statement  string  `json:"statement"`
			Confidence float32 `json:"confidence"`
		} `json:"assistantMemory"`
	}
	f.user.call("POST", fmt.Sprintf("assistant/turns/%d/promote", chatTurn.TurnID), map[string]any{
		"kind":             "decision",
		"includeAssistant": true,
	}, 200, &promoted)
	if promoted.Provenance != "user" || promoted.Source == "" ||
		promoted.AssistantMemory.Provenance != "assistant_claim" || promoted.AssistantMemory.Confidence >= 1 {
		t.Fatalf("unexpected turn promotion provenance split: %+v", promoted)
	}

	savedReply := promoted.AssistantMemory.Statement
	if len(savedReply) > 3000 || len(savedReply) < 2997 || !utf8.ValidString(savedReply) || !strings.HasPrefix(assistantReplyText, savedReply) {
		t.Fatalf("assistant reply was not truncated to a valid UTF-8 prefix within the byte limit (bytes=%d)", len(savedReply))
	}

	// An omitted project inherits the thread project. An explicit empty project saves both notes as personal.
	var personal struct {
		Source          string
		AssistantMemory struct{ Source string }
	}
	f.user.call("POST", fmt.Sprintf("assistant/turns/%d/promote", chatTurn.TurnID), map[string]any{
		"statement":        "Personal reminder to prepare slides",
		"project":          "",
		"includeAssistant": true,
	}, 200, &personal)
	for _, tc := range []struct {
		source  string
		project string
	}{
		{promoted.Source, "Atlas"},
		{promoted.AssistantMemory.Source, "Atlas"},
		{personal.Source, ""},
		{personal.AssistantMemory.Source, ""},
	} {
		var source struct{ Projects []string }
		f.user.call("GET", "sources/"+tc.source, nil, 200, &source)
		if tc.project == "" && len(source.Projects) != 0 || tc.project != "" &&
			(len(source.Projects) != 1 || source.Projects[0] != tc.project) {
			t.Fatalf("source %s has projects %v, expected %q", tc.source, source.Projects, tc.project)
		}
	}

	// Unsupported assistant claim must NOT become confirmed truth.
	var assistantClaimSearch evaluatedSearch
	f.user.call("POST", "memory/search", map[string]string{"question": "Did we decide to migrate Atlas to MongoDB?"}, 200, &assistantClaimSearch)
	if assistantClaimSearch.Status == "supported" || strings.Contains(assistantClaimSearch.Answer, "The recorded decision") {
		t.Fatalf("assistant claim was promoted to confirmed truth: %+v", assistantClaimSearch)
	}

	// Clearing the Home thread removes transcript turns while preserving the promoted memory.
	f.user.call("DELETE", "assistant/turns?thread="+chatTurn.Thread.ID, nil, 200, nil)
	var remainingTurns []any
	f.user.call("GET", "assistant/turns?thread="+chatTurn.Thread.ID, nil, 200, &remainingTurns)
	if len(remainingTurns) != 0 {
		t.Fatalf("expected cleared Home turns, got %+v", remainingTurns)
	}
	var afterClearSearch evaluatedSearch
	f.user.call("POST", "memory/search", map[string]string{"question": "Atlas beta ships Friday"}, 200, &afterClearSearch)
	if afterClearSearch.Status != "supported" || !strings.Contains(afterClearSearch.Answer, "Friday") ||
		len(afterClearSearch.Citations) == 0 || afterClearSearch.Citations[0].ID != promoted.Source {
		t.Fatalf("promoted turn did not survive conversation clearing: %+v", afterClearSearch)
	}

	// Cross-owner isolation: another user cannot promote this owner's turn.
	other := register(t, f.a)
	other.call("POST", fmt.Sprintf("assistant/turns/%d/promote", chatTurn.TurnID), map[string]any{}, 404, nil)

	// Hosted Home mode strips remember & forget from capabilities.
	t.Setenv("CLOUD_MODEL_NAME", "gpt-5")
	t.Setenv("CLOUD_MODEL_URL", "https://api.example.test/v1/chat/completions")
	t.Setenv("CLOUD_MODEL_KEY", "fixture-key")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")
	cfg := defaults()
	cfg.Inference, cfg.Model = "cloud", "gpt-5"
	f.user.call("PATCH", "settings", cfg, 200, nil)
	var hostedReply homeReply
	f.user.call("POST", "assistant/turn", homeInput{Thread: "new", Message: "Remember my timezone", Hosted: true}, 200, &hostedReply)
	if hostedReply.Disclosure == nil {
		t.Fatalf("expected cloud disclosure review in hosted mode, got %+v", hostedReply)
	}
	if strings.Contains(hostedReply.Disclosure.Payload, `"remember"`) || strings.Contains(hostedReply.Disclosure.Payload, `"forget"`) {
		t.Fatalf("hosted Home payload must not expose remember/forget capabilities: %s", hostedReply.Disclosure.Payload)
	}
	_ = os.RemoveAll(f.root)
}
