package home

import (
	"context"
	"strings"
	"testing"
)

func TestHasExplicitBrowserSubmitIntent(t *testing.T) {
	allow := []string{
		"Inspect http://127.0.0.1:43210/form and submit the form with name Ada Lovelace and note Release check passed.",
		"Open http://127.0.0.1:43210/form, fill out name Ada and note hello, and submit it.",
		"Go to http://127.0.0.1:43210/form and send the feedback form with note hello.",
		"Inspect http://127.0.0.1:43210/form and post name Ada.",
		"Inspect http://127.0.0.1:43210/form and save the form with title Demo.",
		"Please inspect http://127.0.0.1:43210/form and update the form with note Ready.",
		"Can you inspect http://127.0.0.1:43210/form and submit the form with name Ada?",
		`Inspect http://127.0.0.1:43210/form and submit the feedback form with name Ada and note "Maybe next week".`,
		`Inspect http://127.0.0.1:43210/form and submit the feedback form with name Ada and note 'Maybe; consider Friday'.`,
		"Inspect http://127.0.0.1:43210/form and submit the feedback form with name Ada and note \u201cShould we meet?\u201d.",
		"Inspect http://127.0.0.1:43210/form and submit the feedback form with name Ada and note `do not submit later`.",
		`Inspect http://127.0.0.1:43210/form and submit the feedback form with name 'O'Brien' and note "Say \"maybe\" soon".`,
	}
	for _, msg := range allow {
		if !hasExplicitBrowserSubmitIntent(msg) {
			t.Errorf("expected explicit submit intent for %q", msg)
		}
	}

	deny := []string{
		"",
		"Inspect http://127.0.0.1:43210/form and summarize what you see. Do not submit anything.",
		"Inspect http://127.0.0.1:43210/form without submitting.",
		"Read http://127.0.0.1:43210/form and tell me the fixture code.",
		"Inspect http://127.0.0.1:43210/form — don't submit or post.",
		"Inspect http://127.0.0.1:43210/form (read-only) and describe the submit button.",
		"Inspect http://127.0.0.1:43210/form and tell me what the update label says.",
		"Inspect http://127.0.0.1:43210/form and check the save text.",
		"Inspect http://127.0.0.1:43210/form. Maybe submit it if it looks good.",
		"Inspect http://127.0.0.1:43210/form. Should I submit it?",
		"Inspect http://127.0.0.1:43210/form and ask me before submitting.",
		"Only inspect http://127.0.0.1:43210/form, never send the form.",
		"Inspect http://127.0.0.1:43210/form and check whether to update it.",
		"Just read http://127.0.0.1:43210/form and note the form fields.",
		`Inspect http://127.0.0.1:43210/form and submit the feedback form with name Ada and note "Maybe next week" — actually don't submit.`,
		`Inspect http://127.0.0.1:43210/form and submit the feedback form with name Ada and note "Ready next week". Maybe hold off.`,
		`Inspect http://127.0.0.1:43210/form and tell me if it says "please submit the form".`,
		`Inspect http://127.0.0.1:43210/form and say "hello. Do not submit.`,
	}
	for _, msg := range deny {
		if hasExplicitBrowserSubmitIntent(msg) {
			t.Errorf("expected NO submit intent for %q", msg)
		}
	}
}

func TestMessageNamesLoopbackOriginBoundary(t *testing.T) {
	if !messageNamesLoopbackOrigin("Inspect http://127.0.0.1:43210/form please", "http://127.0.0.1:43210", "127.0.0.1:43210") {
		t.Fatalf("expected exact origin match")
	}
	if !messageNamesLoopbackOrigin("Check 127.0.0.1:43210/page.", "http://127.0.0.1:43210", "127.0.0.1:43210") {
		t.Fatalf("expected exact host match")
	}
	if messageNamesLoopbackOrigin("Inspect http://127.0.0.1:432100/form", "http://127.0.0.1:43210", "127.0.0.1:43210") {
		t.Fatalf("expected prefix port NOT to match")
	}
	if messageNamesLoopbackOrigin("Inspect http://127.0.0.1:8080/form", "http://127.0.0.1:80", "127.0.0.1:80") {
		t.Fatalf("expected port 80 NOT to match 8080")
	}
}

func TestHomeBrowserPolicyPromptSummaryAndFailClosed(t *testing.T) {
	// Missing capabilities or policy fails closed.
	for _, caps := range []any{
		nil,
		map[string]any{},
		map[string]any{"browserAccess": map[string]any{"enabled": true}},
	} {
		summary := homeBrowserPolicyPromptSummary(caps)
		if !strings.Contains(summary, "reads DISABLED") || !strings.Contains(summary, "writes DISABLED") || !strings.Contains(summary, "fail-closed") {
			t.Fatalf("expected fail-closed summary for %#v, got %q", caps, summary)
		}
	}

	// Missing LoadComputerUsePolicy fails closed.
	empty := New(Deps{})
	manifest := homeBrowserAccessManifest(context.Background(), empty, "u1")
	if manifest["enabled"] != false || manifest["runtimeAvailable"] != false || manifest["browserInspectAvailable"] != false || manifest["browserSubmitAvailable"] != false {
		t.Fatalf("expected fail-closed manifest, got %#v", manifest)
	}

	// Policy enabled, runtime unavailable -> explicit read & write disabled message.
	msgs, err := HomeMessages(map[string]any{
		"message": "Check http://127.0.0.1:43210/page",
		"capabilities": map[string]any{
			"browserAccess": map[string]any{
				"enabled":                 true,
				"runtimeAvailable":        false,
				"allowWrites":             false,
				"emergencyStop":           false,
				"browserInspectAvailable": false,
				"browserSubmitAvailable":  false,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msgs[1]["content"], "reads DISABLED (isolated browser runtime is unavailable)") {
		t.Fatalf("expected runtime unavailable read message, got %q", msgs[1]["content"])
	}
	if !strings.Contains(msgs[1]["content"], "writes DISABLED") {
		t.Fatalf("expected writes disabled message, got %q", msgs[1]["content"])
	}
	if !strings.Contains(msgs[1]["content"], `"trustBoundary"`) {
		t.Fatalf("expected trustBoundary framing in prompt")
	}

	// Emergency stop active even when runtime ready -> explicit stop message.
	msgs, err = HomeMessages(map[string]any{
		"message": "Submit http://127.0.0.1:43210/form",
		"capabilities": map[string]any{
			"browserAccess": map[string]any{
				"enabled":                 true,
				"runtimeAvailable":        true,
				"allowWrites":             true,
				"emergencyStop":           true,
				"browserInspectAvailable": false,
				"browserSubmitAvailable":  false,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msgs[1]["content"], "emergency stop is active") {
		t.Fatalf("expected emergency stop message, got %q", msgs[1]["content"])
	}
}

func TestHomeStepSchemaConstrainsBrowserActions(t *testing.T) {
	uses := func(schema map[string]any) map[string]bool {
		out := map[string]bool{}
		for _, v := range schema["oneOf"].([]map[string]any) {
			if use := schemaVariantUse(v); use != "" {
				out[use] = true
			}
		}
		return out
	}

	// Disabled capabilities omit both browser_inspect and browser_submit.
	u := uses(homeStepSchema(map[string]any{"message": "hello", "capabilities": map[string]any{}}))
	if u["browser_inspect"] || u["browser_submit"] || !u["answer"] {
		t.Fatalf("disabled caps should omit browser tools, got inspect=%v submit=%v", u["browser_inspect"], u["browser_submit"])
	}

	// Enabled before inspect advertises browser_inspect only (must inspect first).
	u = uses(homeStepSchema(map[string]any{
		"message":      "Inspect http://127.0.0.1:43210/form and submit name Ada",
		"capabilities": map[string]any{"browser_inspect": "ok", "browser_submit": "ok"},
	}))
	if !u["browser_inspect"] || u["browser_submit"] {
		t.Fatalf("before inspect should only allow browser_inspect, got inspect=%v submit=%v", u["browser_inspect"], u["browser_submit"])
	}

	// After inspect on read-only prompt -> ONLY answer/clarify (no follow-on tools or browser_submit!).
	obs := []Observation{{Capability: "browser_inspect", Result: map[string]any{"runId": "11111111-1111-4111-8111-111111111111"}}}
	u = uses(homeStepSchema(map[string]any{
		"message":      "Inspect http://127.0.0.1:43210/fact and tell me the code. Do not submit anything.",
		"capabilities": map[string]any{"browser_inspect": "ok", "browser_submit": "ok"},
		"toolResults":  obs,
	}))
	if len(u) != 2 || !u["answer"] || !u["clarify"] {
		t.Fatalf("after read-only inspect should only allow answer/clarify, got %v", u)
	}

	// After inspect on explicit submit prompt with browser_submit advertised -> browser_submit, answer, clarify only.
	u = uses(homeStepSchema(map[string]any{
		"message":      "Inspect http://127.0.0.1:43210/form and submit the form with name Ada",
		"capabilities": map[string]any{"browser_inspect": "ok", "browser_submit": "ok"},
		"toolResults":  obs,
	}))
	if len(u) != 3 || !u["browser_submit"] || !u["answer"] || !u["clarify"] {
		t.Fatalf("after explicit submit inspect should only allow browser_submit/answer/clarify, got %v", u)
	}
}
