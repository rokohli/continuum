package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type assistantThread struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Project string `json:"project,omitempty"`
}

func (a *app) assistantThreads(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	id := r.URL.Query().Get("id")
	if project != "" && !uuidRE.MatchString(project) || id != "" && !uuidRE.MatchString(id) {
		fail(w, 400, "Choose a valid thread or project")
		return
	}
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(t) ORDER BY t.updated_at DESC,t.id),'[]') FROM (
 SELECT t.id,t.title,t.project,e.name AS project_name,t.created_at,t.updated_at,
 (SELECT count(*) FROM home_turns h WHERE (h.owner,h.thread_id)=(t.owner,t.id)) AS turn_count
 FROM assistant_threads t LEFT JOIN entities e ON (e.owner,e.id)=(t.owner,t.project)
 WHERE t.owner=$1 AND ($2='' OR t.project=nullif($2,'')::uuid) AND ($4='' OR t.id=nullif($4,'')::uuid)
 ORDER BY t.updated_at DESC,t.id LIMIT 50 OFFSET $3)t`, uid(r), project, queryOffset(r), id)
}

func validThreadTitle(title string) bool {
	return utf8.RuneCountInString(title) <= 120 && !strings.ContainsRune(title, 0)
}

func (a *app) createAssistantThread(w http.ResponseWriter, r *http.Request) {
	var in struct{ Title, Project string }
	if !decode(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if !validThreadTitle(in.Title) || in.Project != "" && !uuidRE.MatchString(in.Project) {
		fail(w, 400, "Choose a valid title and project")
		return
	}
	if in.Title == "" {
		in.Title = "New thread"
	}
	thread, err := insertAssistantThread(r.Context(), a.db, uid(r), in.Title, in.Project)
	if threadError(w, err) {
		return
	}
	encode(w, 201, thread)
}

type threadQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func insertAssistantThread(ctx context.Context, db threadQueryer, owner, title, project string) (assistantThread, error) {
	var result assistantThread
	err := db.QueryRow(ctx, `INSERT INTO assistant_threads(owner,title,project)
 SELECT $1,$2,nullif($3,'')::uuid WHERE $3='' OR EXISTS(
 SELECT FROM entities WHERE owner=$1 AND id=nullif($3,'')::uuid AND kind IN('project','repository'))
 RETURNING id,title,coalesce(project::text,'')`, owner, title, project).Scan(&result.ID, &result.Title, &result.Project)
	return result, err
}

func threadError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, 404, "Thread or project not found")
	case err != nil:
		internal(w, err)
	default:
		return false
	}
	return true
}

func (a *app) renameAssistantThread(w http.ResponseWriter, r *http.Request) {
	if !uuidRE.MatchString(sqlID(r)) {
		fail(w, 404, "Thread not found")
		return
	}
	var in struct{ Title string }
	if !decode(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || !validThreadTitle(in.Title) {
		fail(w, 400, "Enter a title up to 120 characters")
		return
	}
	var thread assistantThread
	err := a.db.QueryRow(r.Context(), `UPDATE assistant_threads SET title=$3,updated_at=now()
 WHERE owner=$1 AND id=$2 RETURNING id,title,coalesce(project::text,'')`, uid(r), sqlID(r), in.Title).Scan(&thread.ID, &thread.Title, &thread.Project)
	if !threadError(w, err) {
		encode(w, 200, thread)
	}
}

func (a *app) deleteAssistantThread(w http.ResponseWriter, r *http.Request) {
	if !uuidRE.MatchString(sqlID(r)) {
		fail(w, 404, "Thread not found")
		return
	}
	tag, err := a.db.Exec(r.Context(), `DELETE FROM assistant_threads WHERE owner=$1 AND id=$2`, uid(r), sqlID(r))
	if err == nil && tag.RowsAffected() == 0 {
		err = pgx.ErrNoRows
	}
	if !threadError(w, err) {
		encode(w, 200, true)
	}
}

func (a *app) resolveAssistantThread(ctx context.Context, owner, id, title, project string) (assistantThread, error) {
	var thread assistantThread
	if id == "new" {
		return insertAssistantThread(ctx, a.db, owner, title, project)
	}
	if id != "" {
		err := a.db.QueryRow(ctx, `SELECT id,title,coalesce(project::text,'') FROM assistant_threads WHERE owner=$1 AND id=$2`, owner, id).
			Scan(&thread.ID, &thread.Title, &thread.Project)
		return thread, err
	}

	// Serialize implicit thread creation and adoption of writes from pre-thread clients.
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return thread, err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		return thread, err
	}
	err = tx.QueryRow(ctx, `SELECT id,title,coalesce(project::text,'') FROM assistant_threads
 WHERE owner=$1 ORDER BY updated_at DESC,id LIMIT 1 FOR UPDATE`, owner).
		Scan(&thread.ID, &thread.Title, &thread.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		var legacy bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM home_turns WHERE owner=$1 AND thread_id IS NULL)`, owner).Scan(&legacy); err != nil {
			return thread, err
		}
		switch {
		case legacy:
			thread, err = insertAssistantThread(ctx, tx, owner, "Conversation", "")
		case title != "":
			thread, err = insertAssistantThread(ctx, tx, owner, title, project)
		}
	}
	if err != nil {
		return thread, err
	}
	if thread.ID != "" {
		_, err = tx.Exec(ctx, `UPDATE home_turns SET thread_id=(
 SELECT id FROM assistant_threads WHERE owner=$1 ORDER BY created_at,id LIMIT 1)
 WHERE owner=$1 AND thread_id IS NULL`, owner)
		if err != nil {
			return thread, err
		}
	}
	return thread, tx.Commit(ctx)
}

func (a *app) requestAssistantThread(w http.ResponseWriter, r *http.Request) (assistantThread, bool) {
	id := r.URL.Query().Get("thread")
	if id != "" && !uuidRE.MatchString(id) {
		fail(w, 400, "Choose a valid thread")
		return assistantThread{}, false
	}
	thread, err := a.resolveAssistantThread(r.Context(), uid(r), id, "", "")
	return thread, !threadError(w, err)
}

func (a *app) promoteHomeTurn(w http.ResponseWriter, r *http.Request) {
	turnID, err := strconv.ParseInt(r.PathValue("turn"), 10, 64)
	if err != nil || turnID <= 0 {
		fail(w, 404, "Conversation turn not found")
		return
	}
	var in struct {
		Statement        string  `json:"statement,omitempty"`
		Title            string  `json:"title,omitempty"`
		Category         string  `json:"category,omitempty"`
		Kind             string  `json:"kind,omitempty"`
		Project          *string `json:"project,omitempty"`
		IncludeAssistant bool    `json:"includeAssistant,omitempty"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	ctx, owner := r.Context(), uid(r)
	var question, answer, threadID, threadTitle, threadProject string
	err = a.db.QueryRow(ctx, `SELECT h.question,coalesce(h.reply->>'answer',''),t.id::text,t.title,coalesce(t.project::text,'')
 FROM home_turns h JOIN assistant_threads t ON (t.owner,t.id)=(h.owner,h.thread_id)
 WHERE h.owner=$1 AND h.id=$2`, owner, turnID).Scan(&question, &answer, &threadID, &threadTitle, &threadProject)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Conversation turn not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	statement := strings.TrimSpace(in.Statement)
	if statement == "" {
		statement = strings.TrimSpace(question)
	}
	project := threadProject
	if in.Project != nil {
		project = strings.TrimSpace(*in.Project)
	}
	title := strings.TrimSpace(in.Title)
	if title == "" && threadTitle != "" && threadTitle != "Conversation" && threadTitle != "New thread" {
		title = threadTitle
	}
	kind := strings.TrimSpace(in.Kind)
	category := strings.TrimSpace(in.Category)
	if kind == "" && category == "" {
		kind, category = "note", "semantic"
	}
	primary, status, err := a.captureUserKnowledge(ctx, owner, knowledgeCaptureInput{
		Statement: statement,
		Title:     title,
		Category:  category,
		Kind:      kind,
		Project:   project,
		Origin:    "home_promote",
		Extractor: "home/promote",
		Role:      "user",
		ThreadID:  threadID,
		TurnID:    turnID,
	})
	if err != nil {
		if status >= 500 {
			internal(w, err)
			return
		}
		fail(w, status, err.Error())
		return
	}
	out := map[string]any{
		"id":         primary.ID,
		"source":     primary.SourceID,
		"url":        primary.URL,
		"statement":  primary.Statement,
		"category":   primary.Category,
		"provenance": primary.Provenance,
		"memory":     json.RawMessage(primary.Raw),
	}
	answer = strings.TrimSpace(strings.ReplaceAll(answer, "\x00", ""))
	if in.IncludeAssistant && answer != "" {
		if len(answer) > maxKnowledgeStatementBytes {
			end := maxKnowledgeStatementBytes
			for !utf8.RuneStart(answer[end]) {
				end--
			}
			answer = answer[:end]
		}
		assistantNote, aStatus, aErr := a.captureUserKnowledge(ctx, owner, knowledgeCaptureInput{
			Statement: answer,
			Title:     "Assistant reply (unconfirmed)",
			Category:  "semantic",
			Kind:      "fact",
			Project:   project,
			Origin:    "home_promote",
			Extractor: "home/promote/assistant",
			Role:      "assistant",
			ThreadID:  threadID,
			TurnID:    turnID,
		})
		if aErr != nil {
			if aStatus >= 500 {
				internal(w, aErr)
				return
			}
			fail(w, aStatus, aErr.Error())
			return
		}
		out["assistantMemory"] = json.RawMessage(assistantNote.Raw)
	}
	encode(w, 200, out)
}
