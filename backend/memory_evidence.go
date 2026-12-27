package main

import "continuum/internal/memory"

type evidenceSpan = memory.EvidenceSpan
type searchEvidence = memory.SearchEvidence

func evidenceTerms(text string, projectTerms []string) []string {
	return memory.EvidenceTerms(text, projectTerms)
}

func includesTerms(text string, terms []string) bool {
	return memory.IncludesTerms(text, terms)
}

func parseDatedDiscussion(question string, scope searchContext) memory.DiscussionQuery {
	return memory.ParseDatedDiscussion(question, scope)
}

func assessSearchEvidence(question string, scope searchContext, hits []searchResult) searchEvidence {
	return memory.AssessSearchEvidence(question, scope, hits)
}
