package main

import (
	"errors"
	"math"
	"slices"
)

type codingProviderStatus struct {
	Agent          string   `json:"agent"`
	Ready          bool     `json:"ready"`
	Intents        []string `json:"intents"`
	Reliability    *float64 `json:"reliability"`
	CostCents      *float64 `json:"costCents"`
	TotalTokens    *int64   `json:"totalTokens"`
	LatencyMS      *int64   `json:"latencyMs"`
	QuotaRemaining *int64   `json:"quotaRemaining"`
}

// Candidates are already scoped to providers permitted for this request.
func chooseCodingProvider(intent, override string, candidates []codingProviderStatus) (string, error) {
	switch intent {
	case "coding", "review", "triage":
	default:
		return "", errors.New("Unsupported coding intent")
	}
	eligible := make([]codingProviderStatus, 0, len(candidates))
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

	eligible = narrowCodingProviders(eligible, func(p codingProviderStatus) (float64, bool) {
		if p.Reliability == nil || !(*p.Reliability >= 0 && *p.Reliability <= 1) {
			return 0, false
		}
		return -*p.Reliability, true
	})
	eligible = narrowCodingProviders(eligible, func(p codingProviderStatus) (float64, bool) {
		if p.CostCents == nil || !(*p.CostCents >= 0) || math.IsInf(*p.CostCents, 0) {
			return 0, false
		}
		return *p.CostCents, true
	})
	eligible = narrowCodingProviders(eligible, func(p codingProviderStatus) (float64, bool) {
		if p.TotalTokens == nil || *p.TotalTokens < 0 {
			return 0, false
		}
		return float64(*p.TotalTokens), true
	})
	eligible = narrowCodingProviders(eligible, func(p codingProviderStatus) (float64, bool) {
		if p.LatencyMS == nil || *p.LatencyMS < 0 {
			return 0, false
		}
		return float64(*p.LatencyMS), true
	})
	return eligible[0].Agent, nil
}

// Use a metric only when it is comparable across the remaining candidates.
func narrowCodingProviders(candidates []codingProviderStatus, measure func(codingProviderStatus) (float64, bool)) []codingProviderStatus {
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
	return slices.DeleteFunc(candidates, func(provider codingProviderStatus) bool {
		value, _ := measure(provider)
		return value != best
	})
}

func chooseCodingFallback(intent, previous string, definitelyNotStarted bool, approved []codingProviderStatus) (string, error) {
	if !definitelyNotStarted {
		return "", errors.New("Coding provider may have started; reconcile before retrying")
	}
	if previous == "" || !slices.ContainsFunc(approved, func(p codingProviderStatus) bool { return p.Agent == previous }) {
		return "", errors.New("Original coding provider is outside the approved set")
	}
	remaining := slices.DeleteFunc(slices.Clone(approved), func(p codingProviderStatus) bool { return p.Agent == previous })
	return chooseCodingProvider(intent, "auto", remaining)
}
