package main

import "continuum/internal/memory"

type answerEvidence = memory.AnswerEvidence
type answerPlan = memory.AnswerPlan
type modelAnswerMetrics = memory.ModelAnswerMetrics
type answerFailure = memory.AnswerFailure

func answerRegistry(question string, sources []searchResult) []answerEvidence {
	return memory.AnswerRegistry(question, sources)
}

func answerSchema(status string, registry []answerEvidence) map[string]any {
	return memory.AnswerSchema(status, registry)
}

func validateAnswerPlan(raw string, status, question string, registry []answerEvidence) ([][]answerEvidence, bool, error) {
	return memory.ValidateAnswerPlan(raw, status, question, registry)
}

func renderAnswer(question string, assessment searchEvidence, claims [][]answerEvidence) searchEvidence {
	return memory.RenderAnswer(question, assessment, claims)
}
