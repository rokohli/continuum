package main

import (
	"context"
	"time"

	"continuum/internal/actions"
	"continuum/internal/core"
)

var (
	projectDefaultCalendar  = actions.ProjectDefaultCalendar
	reviewStart             = "<!-- continuum:project-review -->"
	reviewEnd               = "<!-- /continuum:project-review -->"
)

const (
	projectReviewTaskScope     = actions.ProjectReviewTaskScope
	projectReviewTaskHash      = actions.ProjectReviewTaskHash
	projectReviewSupersessions = actions.ProjectReviewSupersessions
	currentAuthoredNote        = actions.CurrentAuthoredNote
	projectReviewDecisionHash  = actions.ProjectReviewDecisionHash
)

func projectCalendarTiming(goal, clarification, defaultZone string, p *action) error {
	return actions.ProjectCalendarTiming(goal, clarification, defaultZone, p)
}

func projectReviewDuration(goal string) (time.Duration, error) {
	return actions.ProjectReviewDuration(goal)
}

type reviewSource = core.ReviewSource
type reviewEntry = core.ReviewEntry
type reviewDocument = core.ReviewDocument
type reviewTask = core.ReviewTask

type reviewRecord struct {
	reviewSource
	Kind, State, Body string
	ContentHash       string `json:"hash"`
	Superseded        []string
	SupersededHash    string `json:"decision_hash"`
}

func (r reviewRecord) toActions() actions.ReviewRecord {
	return actions.ReviewRecord{
		ReviewSource:   r.reviewSource,
		Kind:           r.Kind,
		State:          r.State,
		Body:           r.Body,
		ContentHash:    r.ContentHash,
		Superseded:     r.Superseded,
		SupersededHash: r.SupersededHash,
	}
}

type checklistFile struct{ id, title, url, path string }

func checklistChoices(project string, files []checklistFile) string {
	converted := make([]actions.ChecklistFile, len(files))
	for i, f := range files {
		converted[i] = actions.ChecklistFile{ID: f.id, Title: f.title, URL: f.url, Path: f.path}
	}
	return actions.ChecklistChoices(project, converted)
}

func chooseChecklist(files []checklistFile, choice string) (checklistFile, bool) {
	converted := make([]actions.ChecklistFile, len(files))
	for i, f := range files {
		converted[i] = actions.ChecklistFile{ID: f.id, Title: f.title, URL: f.url, Path: f.path}
	}
	chosen, ok := actions.ChooseChecklist(converted, choice)
	return checklistFile{id: chosen.ID, title: chosen.Title, url: chosen.URL, path: chosen.Path}, ok
}

func chooseChecklistPath(paths []string, message string) (string, bool) {
	return actions.ChooseChecklistPath(paths, message)
}

func focusReviewEvidence(goal string, tasks []reviewTask, sources []reviewRecord) ([]reviewTask, []reviewRecord) {
	converted := make([]actions.ReviewRecord, len(sources))
	for i, s := range sources {
		converted[i] = s.toActions()
	}
	tOut, sOut := actions.FocusReviewEvidence(goal, tasks, converted)
	out := make([]reviewRecord, len(sOut))
	for i, s := range sOut {
		out[i] = reviewRecord{
			reviewSource:   s.ReviewSource,
			Kind:           s.Kind,
			State:          s.State,
			Body:           s.Body,
			ContentHash:    s.ContentHash,
			Superseded:     s.Superseded,
			SupersededHash: s.SupersededHash,
		}
	}
	return tOut, out
}

func reviewEntries(tasks []reviewTask, sources []reviewRecord) []reviewEntry {
	converted := make([]actions.ReviewRecord, len(sources))
	for i, s := range sources {
		converted[i] = s.toActions()
	}
	return actions.ReviewEntries(tasks, converted)
}

func renderProjectReview(doc *reviewDocument, ids []string) (string, error) {
	return actions.RenderProjectReview(doc, ids)
}

func (a *app) prepareProjectReview(ctx context.Context, owner string, req workflowInput, evidence *workflowContext) (*checklistPromptInfo, *serviceError) {
	return a.actions().PrepareProjectReview(ctx, owner, req, evidence)
}
