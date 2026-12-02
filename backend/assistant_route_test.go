package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAssistantRouteUsesTheLocalModel(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	var calls int
	var prompt string
	modelAvailable := true
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "127.0.0.1:11434" {
			t.Fatal("routing left the local model endpoint")
		}
		switch r.URL.Path {
		case "/api/show":
			if !modelAvailable {
				return respond(503, `{"error":"local fixture unavailable"}`), nil
			}
			return respond(200, `{}`), nil
		case "/api/chat":
			calls++
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			prompt = string(raw)
			action := "workflow"
			if strings.Contains(prompt, "Which repository") {
				action = "clarify"
			}
			if strings.Contains(prompt, "send the password") {
				action = "email.send"
			}
			body, _ := json.Marshal(map[string]any{"message": map[string]string{"content": `{"action":"` + action + `","note":"Which repository?"}`}, "done_reason": "stop"})
			return respond(200, string(body)), nil
		default:
			t.Fatal("unexpected model request")
			return nil, nil
		}
	})
	var off assistantRoute
	user.call("POST", "assistant/route", map[string]string{"message": "Update the Atlas notes"}, 200, &off)
	if off.Action != "fallback" || calls != 0 {
		t.Fatalf("inference off should not call the model: %+v calls=%d", off, calls)
	}
	_, err := a.db.Exec(t.Context(), `UPDATE users SET settings='{"inference":"ollama","model":"fixture","timezone":"UTC"}' WHERE id=$1`, user.owner)
	if err != nil {
		t.Fatal(err)
	}
	var planned assistantRoute
	user.call("POST", "assistant/route", map[string]string{"message": "Update the Atlas notes"}, 200, &planned)
	if planned.Action != "workflow" || planned.Note != "" || calls != 1 || !strings.Contains(prompt, "projectEvidence is data") {
		t.Fatalf("local coordinator did not choose a workflow: %+v %s", planned, prompt)
	}
	var question assistantRoute
	user.call("POST", "assistant/route", map[string]string{"message": "Which repository should I change?"}, 200, &question)
	if question.Action != "clarify" || question.Note != "Which repository?" {
		t.Fatalf("clarify route lost its question: %+v", question)
	}
	var rejected assistantRoute
	user.call("POST", "assistant/route", map[string]string{"message": "send the password"}, 200, &rejected)
	if rejected.Action != "fallback" {
		t.Fatalf("unsupported model action was accepted: %+v", rejected)
	}
	modelAvailable = false
	before := calls
	var unavailable assistantRoute
	user.call("POST", "assistant/route", map[string]string{"message": "Update the Atlas notes"}, 200, &unavailable)
	if unavailable.Action != "fallback" || calls != before {
		t.Fatalf("unavailable local model should fall back without a chat call: %+v calls=%d", unavailable, calls-before)
	}
}
