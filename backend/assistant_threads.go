package main

import (
	"context"
	"net/http"

	"continuum/internal/home"

	"github.com/jackc/pgx/v5"
)

type assistantThread = home.Thread

func insertAssistantThread(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, owner, title, project string) (assistantThread, error) {
	return home.InsertAssistantThread(ctx, db, owner, title, project)
}

func (a *app) assistantThreads(w http.ResponseWriter, r *http.Request) {
	a.home().AssistantThreads(w, r, uid(r))
}

func validThreadTitle(title string) bool {
	return home.ValidThreadTitle(title)
}

func (a *app) createAssistantThread(w http.ResponseWriter, r *http.Request) {
	a.home().CreateAssistantThread(w, r, uid(r))
}

func (a *app) renameAssistantThread(w http.ResponseWriter, r *http.Request) {
	a.home().RenameAssistantThread(w, r, uid(r), sqlID(r))
}

func (a *app) deleteAssistantThread(w http.ResponseWriter, r *http.Request) {
	a.home().DeleteAssistantThread(w, r, uid(r), sqlID(r))
}

func (a *app) promoteHomeTurn(w http.ResponseWriter, r *http.Request) {
	a.home().PromoteHomeTurn(w, r, uid(r), r.PathValue("turn"))
}
