package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

type AnswerEvidence struct {
	ID          string       `json:"id"`
	SourceID    string       `json:"-"`
	Kind        string       `json:"source_type"`
	Provider    string       `json:"provider"`
	Passage     string       `json:"passage"`
	Attribution string       `json:"attribution"`
	At          *time.Time   `json:"source_date"`
	State       string       `json:"record_state,omitempty"`
	Support     string       `json:"support"`
	Part        int          `json:"question_part"`
	Span        EvidenceSpan `json:"-"`
	Version     string       `json:"-"`
}

type AnswerPlan struct {
	Status     string   `json:"answer_status"`
	ClaimOrder []string `json:"claim_order"`
}

type ModelAnswerMetrics struct {
	InferenceUS    int64  `json:"inference_us"`
	VerificationUS int64  `json:"verification_us"`
	InputTokens    *int   `json:"input_tokens,omitempty"`
	OutputTokens   *int   `json:"output_tokens,omitempty"`
	SchemaValid    bool   `json:"schema_valid"`
	Failure        string `json:"failure,omitempty"`
}

type AnswerFailure string

func (e AnswerFailure) Error() string { return string(e) }

func AnswerRegistry(question string, sources []SearchResult) []AnswerEvidence {
	entries := []AnswerEvidence{}
	size := 0
	for i, s := range sources {
		if s.ID == "" || len(s.Evidence) == 0 {
			return nil
		}
		for j, span := range s.Evidence {
			if strings.TrimSpace(span.Text) == "" || (span.Category != "direct" && span.Category != "rejected" &&
				!(span.Category == "historical" && HistoryIntentRE.MatchString(question))) {
				return nil
			}
			size += len(span.Text)
			if size > 5500 || len(entries) == 24 {
				return nil
			}
			role := s.Role
			if s.Correction != "" {
				role = "user"
			}
			entries = append(entries, AnswerEvidence{
				ID: fmt.Sprintf("E%d_%d", i+1, j+1), SourceID: s.ID, Kind: s.Kind, Provider: s.Provider,
				Passage: span.Text, Attribution: role, At: s.At, State: span.State,
				Support: span.Category, Part: span.Part + 1, Span: span, Version: s.Version,
			})
		}
	}
	return entries
}

func AnswerSchema(status string, registry []AnswerEvidence) map[string]any {
	ids := make([]string, len(registry))
	for i, entry := range registry {
		ids[i] = entry.ID
	}
	return map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"answer_status", "claim_order"},
		"properties": map[string]any{
			"answer_status": map[string]any{"type": "string", "enum": []string{status}},
			"claim_order": map[string]any{"type": "array", "minItems": 1, "maxItems": len(ids),
				"items": map[string]any{"type": "string", "enum": ids}},
		},
	}
}

func ValidateAnswerPlan(raw string, status, question string, registry []AnswerEvidence) ([][]AnswerEvidence, bool, error) {
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.DisallowUnknownFields()
	var plan AnswerPlan
	if len(raw) > 5500 || decoder.Decode(&plan) != nil || decoder.Decode(new(any)) != io.EOF ||
		!slices.Contains([]string{"supported", "partial", "conflicting", "insufficient"}, plan.Status) ||
		len(plan.ClaimOrder) == 0 || len(plan.ClaimOrder) > len(registry) {
		return nil, false, AnswerFailure("invalid_structure")
	}
	if plan.Status != status {
		return nil, false, AnswerFailure("status_mismatch")
	}
	byID := make(map[string]AnswerEvidence, len(registry))
	seen := map[string]bool{}
	type coverage struct {
		part                                           int
		support, provider, passage, attribution, state string
	}
	group := func(e AnswerEvidence) coverage {
		key := coverage{part: e.Part, support: e.Support, passage: e.Passage, attribution: e.Attribution, state: e.State}
		if SourceComparisonRE.MatchString(strings.ToLower(question)) || HistoryIntentRE.MatchString(question) {
			key.provider = e.Provider
		}
		return key
	}
	required := map[coverage]bool{}
	for _, e := range registry {
		byID[e.ID] = e
		required[group(e)] = true
	}
	var claims [][]AnswerEvidence
	for _, id := range plan.ClaimOrder {
		entry, ok := byID[id]
		if !ok {
			return nil, false, AnswerFailure("unknown_evidence_id")
		}
		if seen[id] {
			return nil, true, AnswerFailure("duplicate_evidence_id")
		}
		seen[id] = true
		delete(required, group(entry))
		prior := slices.IndexFunc(claims, func(claim []AnswerEvidence) bool {
			return SameClaim(claim[0], entry)
		})
		if prior >= 0 {
			claims[prior] = append(claims[prior], entry)
		} else {
			claims = append(claims, []AnswerEvidence{entry})
		}
	}
	if len(required) != 0 {
		return nil, true, AnswerFailure("incomplete_answer")
	}
	return claims, true, nil
}

func SameClaim(a, b AnswerEvidence) bool {
	return a.Passage == b.Passage && a.Support == b.Support && a.Attribution == b.Attribution && a.State == b.State
}

var embeddedCitation = regexp.MustCompile(`\[([0-9]+)\]`)

func RenderAnswer(question string, assessment SearchEvidence, claims [][]AnswerEvidence) SearchEvidence {
	if HistoryIntentRE.MatchString(question) && !slices.ContainsFunc(claims, func(c []AnswerEvidence) bool {
		return len(c) != 1 || c[0].At == nil
	}) {
		slices.SortStableFunc(claims, func(a, b []AnswerEvidence) int { return a[0].At.Compare(*b[0].At) })
	}
	result := SearchEvidence{Status: assessment.Status}
	sources := make(map[string]SearchResult, len(assessment.Citations))
	for _, source := range assessment.Citations {
		sources[source.ID] = source
	}
	sourceNumbers := map[string]int{}
	var sentences []string
	for _, claim := range claims {
		lead := claim[0]
		text := embeddedCitation.ReplaceAllString(lead.Passage, "［${1}］")
		if label := EvidenceLabels[lead.Support]; label != "" {
			text = label + " — " + text
		} else if suffix, ok := strings.CutPrefix(text, "We decided to "); ok && lead.Attribution == "user" && lead.Support == "direct" {
			text = "The recorded decision was to " + suffix
		} else if strings.HasPrefix(text, "I ") || strings.HasPrefix(text, "We ") {
			text = "“" + text + "”"
		}
		used := map[int]bool{}
		for _, e := range claim {
			number := sourceNumbers[e.SourceID]
			if number == 0 {
				source := sources[e.SourceID]
				source.Evidence = nil
				result.Citations = append(result.Citations, source)
				number = len(result.Citations)
				sourceNumbers[e.SourceID] = number
			}
			evidence := &result.Citations[number-1].Evidence
			if !slices.ContainsFunc(*evidence, func(prior EvidenceSpan) bool {
				return prior.Text == e.Span.Text && prior.Category == e.Span.Category
			}) {
				*evidence = append(*evidence, e.Span)
			}
			if !used[number] {
				text += fmt.Sprintf(" [%d]", number)
				used[number] = true
			}
		}
		sentences = append(sentences, text)
	}
	result.Answer = strings.Join(sentences, " ")
	if result.Status == "partial" {
		result.Answer = "The sources support part of the question. " + result.Answer + " I couldn’t verify the rest."
	}
	return result
}
