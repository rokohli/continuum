package execengine

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"continuum/internal/core"
)

// CodingEvent represents a normalized timeline event emitted by a coding runner spool.
type CodingEvent struct {
	Stage   string `json:"stage"`
	Phase   string `json:"phase"`
	Summary string `json:"summary"`
	At      string `json:"at,omitempty"`
}

// NormalizeCodingEvent validates and normalizes a raw JSONL event line from a coding spool.
func NormalizeCodingEvent(line string) (CodingEvent, error) {
	var input struct{ Stage, Phase, At string }
	if err := json.Unmarshal([]byte(line), &input); err != nil {
		return CodingEvent{}, errors.New("invalid coding event")
	}
	event := CodingEvent{Stage: input.Stage}
	if at, err := time.Parse(time.RFC3339Nano, input.At); err == nil {
		event.At = at.UTC().Format(time.RFC3339Nano)
	}
	running := "Running coding agent"
	switch input.Phase {
	case "Running Codex", "Running Claude Code", "Running Antigravity", "Running Grok":
		running = input.Phase
	}
	switch input.Stage {
	case "routing":
		event.Phase, event.Summary = "Choosing an approved agent", "Using the approved fallback agent."
	case "sandbox":
		event.Phase, event.Summary = "Preparing isolated workspace", "Preparing a workspace from the approved commit."
	case "provider_started":
		event.Phase, event.Summary = running, "The coding agent started."
	case "command", "tool", "file_change":
		event.Phase, event.Summary = running, "The coding agent is working in the isolated workspace."
	case "usage":
		event.Phase, event.Summary = running, "The coding agent reported usage."
	case "diff_ready":
		event.Phase, event.Summary = "Collecting changes and report", "Checking changes in the isolated workspace."
	case "report_ready":
		event.Phase, event.Summary = "Report ready", "The report and available changes are ready for review."
	case "error":
		event.Phase, event.Summary = "Agent reported an error", "See the run outcome for next steps."
	default:
		// Keep one database row per line so polling can resume by event count.
		event.Stage, event.Phase, event.Summary = "provider_update", running, "The coding agent reported progress."
	}
	return event, nil
}

// ChooseCodingProvider selects the highest-ranked eligible provider for an intent and optional override.
// Candidates are already scoped to providers permitted for this request.
func ChooseCodingProvider(intent, override string, candidates []core.CodingProviderStatus) (string, error) {
	switch intent {
	case "coding", "review", "triage":
	default:
		return "", errors.New("Unsupported coding intent")
	}
	eligible := make([]core.CodingProviderStatus, 0, len(candidates))
	for _, provider := range candidates {
		if provider.Agent == "" || provider.Agent == "auto" || !provider.Ready || !slices.Contains(provider.Intents, intent) ||
			provider.QuotaRemaining != nil && *provider.QuotaRemaining <= 0 {
			continue
		}
		if override != "" && override != "auto" && provider.Agent != override {
			continue
		}
		eligible = append(eligible, provider)
	}
	if len(eligible) == 0 {
		return "", errors.New("No permitted coding provider is ready for this task")
	}

	eligible = narrowCodingProviders(eligible, func(p core.CodingProviderStatus) (float64, bool) {
		if p.Reliability == nil || !(*p.Reliability >= 0 && *p.Reliability <= 1) {
			return 0, false
		}
		return -*p.Reliability, true
	})
	eligible = narrowCodingProviders(eligible, func(p core.CodingProviderStatus) (float64, bool) {
		if p.CostCents == nil || !(*p.CostCents >= 0) || math.IsInf(*p.CostCents, 0) {
			return 0, false
		}
		return *p.CostCents, true
	})
	eligible = narrowCodingProviders(eligible, func(p core.CodingProviderStatus) (float64, bool) {
		if p.TotalTokens == nil || *p.TotalTokens < 0 {
			return 0, false
		}
		return float64(*p.TotalTokens), true
	})
	eligible = narrowCodingProviders(eligible, func(p core.CodingProviderStatus) (float64, bool) {
		if p.LatencyMS == nil || *p.LatencyMS < 0 {
			return 0, false
		}
		return float64(*p.LatencyMS), true
	})
	return eligible[0].Agent, nil
}

// narrowCodingProviders uses a metric only when it is comparable across the remaining candidates.
func narrowCodingProviders(candidates []core.CodingProviderStatus, measure func(core.CodingProviderStatus) (float64, bool)) []core.CodingProviderStatus {
	if len(candidates) < 2 {
		return candidates
	}
	best := math.Inf(1)
	for _, provider := range candidates {
		value, known := measure(provider)
		if !known {
			return candidates
		}
		best = min(best, value)
	}
	return slices.DeleteFunc(candidates, func(provider core.CodingProviderStatus) bool {
		value, _ := measure(provider)
		return value != best
	})
}

// ChooseCodingFallback selects an approved fallback provider when the original provider definitely did not start.
func ChooseCodingFallback(intent, previous string, definitelyNotStarted bool, approved []core.CodingProviderStatus) (string, error) {
	if !definitelyNotStarted {
		return "", errors.New("Coding provider may have started; reconcile before retrying")
	}
	if previous == "" || !slices.ContainsFunc(approved, func(p core.CodingProviderStatus) bool { return p.Agent == previous }) {
		return "", errors.New("Original coding provider is outside the approved set")
	}
	remaining := slices.DeleteFunc(slices.Clone(approved), func(p core.CodingProviderStatus) bool { return p.Agent == previous })
	return ChooseCodingProvider(intent, "auto", remaining)
}
