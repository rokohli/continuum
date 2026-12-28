package main

import (
	"context"
	"time"

	"continuum/internal/home"
)

type assistantItem = home.Item
type assistantReply = home.AssistantReply
type assistantWork = home.Work

var (
	calendarQuestion     = home.CalendarQuestionRE
	projectWorkQuestion  = home.ProjectWorkQuestionRE
	nextProjectItem      = home.NextProjectItemRE
	projectRecapQuestion = home.ProjectRecapQuestionRE
)

func assistantPrompt(question string) string { return home.AssistantPrompt(question) }

func (a *app) assistantContext(ctx context.Context, owner, question, zone string, now time.Time) (assistantReply, bool, error) {
	return a.home().AssistantContext(ctx, owner, question, zone, now)
}

func agendaWindow(now time.Time, period string) (time.Time, time.Time) {
	return home.AgendaWindow(now, period)
}

func (a *app) findWork(ctx context.Context, owner, name, query string, next bool) (assistantReply, error) {
	return a.home().FindWork(ctx, owner, name, query, next)
}
