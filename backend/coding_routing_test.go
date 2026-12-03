package main

import "testing"

func TestCodingRoutingAgainstFixedProvider(t *testing.T) {
	regular := codingProviderStatus{Agent: "codex", Ready: true, Intents: []string{"coding", "review", "triage"}}
	alternative := codingProviderStatus{Agent: "claude", Ready: true, Intents: []string{"coding", "review", "triage"}}
	codexReliability, claudeReliability, baselineReliability := 0.82, 0.91, 0.90
	codexCost, claudeCost := 9.0, 5.0
	codexLatency, claudeLatency, exhausted := int64(700), int64(500), int64(0)
	tests := []struct {
		name, intent, want string
		update             func(*codingProviderStatus, *codingProviderStatus)
		fixedAvailable     bool
	}{
		{"unknowns preserve fixed preference", "coding", "codex", func(_, c *codingProviderStatus) {
			c.Reliability = &claudeReliability
		}, true},
		{"readiness", "coding", "claude", func(c, _ *codingProviderStatus) { c.Ready = false }, false},
		{"declared capability", "review", "claude", func(c, _ *codingProviderStatus) { c.Intents = []string{"coding"} }, false},
		{"known quota exhaustion", "triage", "claude", func(c, _ *codingProviderStatus) { c.QuotaRemaining = &exhausted }, false},
		{"measured reliability takes precedence", "coding", "claude", func(c, d *codingProviderStatus) {
			c.Reliability, d.Reliability = &codexReliability, &claudeReliability
			c.CostCents, d.CostCents = &claudeCost, &codexCost
		}, true},
		{"cost resolves a reliability tie", "coding", "claude", func(c, d *codingProviderStatus) {
			c.Reliability, d.Reliability = &baselineReliability, &baselineReliability
			c.CostCents, d.CostCents = &codexCost, &claudeCost
		}, true},
		{"measured latency breaks the remaining tie", "coding", "claude", func(c, d *codingProviderStatus) {
			c.LatencyMS, d.LatencyMS = &codexLatency, &claudeLatency
		}, true},
	}
	fixedPassed, autoPassed := 0, 0
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			candidates := []codingProviderStatus{regular, alternative}
			tc.update(&candidates[0], &candidates[1])
			got, err := chooseCodingProvider(tc.intent, "auto", candidates)
			if err != nil || got != tc.want {
				t.Fatalf("automatic choice = %q, %v; want %q", got, err, tc.want)
			}
			autoPassed++
			fixed, fixedErr := chooseCodingProvider(tc.intent, "codex", candidates)
			if tc.fixedAvailable && (fixedErr != nil || fixed != "codex") || !tc.fixedAvailable && (fixedErr == nil || fixed != "") {
				t.Fatalf("fixed choice = %q, %v; availability %t", fixed, fixedErr, tc.fixedAvailable)
			}
			if fixedErr == nil {
				fixedPassed++
			}
			if candidates[0].Agent != "codex" || candidates[1].Agent != "claude" {
				t.Fatal("routing mutated the candidate list")
			}
		})
	}
	t.Logf("fixture availability automatic=%d/%d fixed-codex=%d/%d", autoPassed, len(tests), fixedPassed, len(tests))
}

func TestCodingRoutingRejectsUnavailableAndUnapprovedProviders(t *testing.T) {
	unavailable := codingProviderStatus{Agent: "codex", Intents: []string{"review"}}
	alternative := codingProviderStatus{Agent: "claude", Ready: true, Intents: []string{"review"}}
	approved := []codingProviderStatus{unavailable, alternative}
	if got, err := chooseCodingProvider("review", "codex", approved); err == nil || got != "" {
		t.Fatalf("explicit unavailable provider changed to %q: %v", got, err)
	}
	if got, err := chooseCodingProvider("review", "grok", approved); err == nil || got != "" {
		t.Fatalf("unapproved override changed to %q: %v", got, err)
	}
	if got, err := chooseCodingProvider("unsupported", "", approved); err == nil || got != "" {
		t.Fatalf("unsupported intent passed with %q: %v", got, err)
	}
	if got, err := chooseCodingFallback("review", "codex", true, approved); err != nil || got != "claude" {
		t.Fatalf("approved preflight fallback = %q, %v", got, err)
	}
	if got, err := chooseCodingFallback("review", "codex", false, approved); err == nil || got != "" {
		t.Fatalf("possibly started run fell back to %q: %v", got, err)
	}
	if got, err := chooseCodingFallback("review", "grok", true, approved); err == nil || got != "" {
		t.Fatalf("unapproved prior run fell back to %q: %v", got, err)
	}
	if got, err := chooseCodingFallback("review", "codex", true, approved[:1]); err == nil || got != "" {
		t.Fatalf("unapproved fallback returned %q: %v", got, err)
	}
}

func TestCodingRoutingUsesComparableTokenTotals(t *testing.T) {
	lower, higher := int64(20_000), int64(30_000)
	candidates := []codingProviderStatus{
		{Agent: "codex", Ready: true, Intents: []string{"review"}, TotalTokens: &higher},
		{Agent: "claude", Ready: true, Intents: []string{"review"}, TotalTokens: &lower},
	}
	if got, err := chooseCodingProvider("review", "auto", candidates); err != nil || got != "claude" {
		t.Fatalf("automatic choice = %q, %v; want lower observed token use", got, err)
	}
	candidates[0].TotalTokens = nil
	if got, err := chooseCodingProvider("review", "auto", candidates); err != nil || got != "codex" {
		t.Fatalf("incomplete measurements changed the fixed preference to %q, %v", got, err)
	}
}
