package home

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"continuum/internal/core"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

type threadQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// ValidThreadTitle reports whether title meets length and null-byte constraints.
func ValidThreadTitle(title string) bool {
	return utf8.RuneCountInString(title) <= 120 && !strings.ContainsRune(title, 0)
}

// NormalizeHomeFilePath strips CONTINUUM_FILES_DISPLAY_ROOT when present.
func NormalizeHomeFilePath(p string) string {
	p = strings.TrimSpace(p)
	if root := strings.TrimRight(strings.TrimSpace(os.Getenv("CONTINUUM_FILES_DISPLAY_ROOT")), "/"); root != "" {
		if trimmed, ok := strings.CutPrefix(p, root+"/"); ok {
			return trimmed
		}
	}
	return p
}

// AssistantThreads serves GET /api/assistant/threads.
func (s *Service) AssistantThreads(w http.ResponseWriter, r *http.Request, owner string) {
	project := r.URL.Query().Get("project")
	id := r.URL.Query().Get("id")
	if project != "" && !core.UUIDRE.MatchString(project) || id != "" && !core.UUIDRE.MatchString(id) {
		core.Fail(w, 400, "Choose a valid thread or project")
		return
	}
	core.QueryJSON(r.Context(), s.deps.DB, w, `SELECT coalesce(jsonb_agg(to_jsonb(t) ORDER BY t.updated_at DESC,t.id),'[]') FROM (
 SELECT t.id,t.title,t.project,e.name AS project_name,t.created_at,t.updated_at,
 (SELECT count(*) FROM home_turns h WHERE (h.owner,h.thread_id)=(t.owner,t.id)) AS turn_count
 FROM assistant_threads t LEFT JOIN entities e ON (e.owner,e.id)=(t.owner,t.project)
 WHERE t.owner=$1 AND ($2='' OR t.project=nullif($2,'')::uuid) AND ($4='' OR t.id=nullif($4,'')::uuid)
 ORDER BY t.updated_at DESC,t.id LIMIT 50 OFFSET $3)t`, owner, project, core.QueryOffset(r), id)
}

// CreateAssistantThread serves POST /api/assistant/threads.
func (s *Service) CreateAssistantThread(w http.ResponseWriter, r *http.Request, owner string) {
	var in struct{ Title, Project string }
	if !core.Decode(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if !ValidThreadTitle(in.Title) || in.Project != "" && !core.UUIDRE.MatchString(in.Project) {
		core.Fail(w, 400, "Choose a valid title and project")
		return
	}
	if in.Title == "" {
		in.Title = "New thread"
	}
	thread, err := InsertAssistantThread(r.Context(), s.deps.DB, owner, in.Title, in.Project)
	if ThreadError(w, err) {
		return
	}
	core.Encode(w, 201, thread)
}

// InsertAssistantThread inserts a new assistant_threads row validated against owner project/repository entities.
func InsertAssistantThread(ctx context.Context, db threadQueryer, owner, title, project string) (Thread, error) {
	var result Thread
	err := db.QueryRow(ctx, `INSERT INTO assistant_threads(owner,title,project)
 SELECT $1,$2,nullif($3,'')::uuid WHERE $3='' OR EXISTS(
 SELECT FROM entities WHERE owner=$1 AND id=nullif($3,'')::uuid AND kind IN('project','repository'))
 RETURNING id,title,coalesce(project::text,'')`, owner, title, project).Scan(&result.ID, &result.Title, &result.Project)
	return result, err
}

// ThreadError maps pgx thread lookup errors to HTTP 404/500 responses.
func ThreadError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		core.Fail(w, 404, "Thread or project not found")
	case err != nil:
		core.Internal(w, err)
	default:
		return false
	}
	return true
}

// RenameAssistantThread serves PATCH /api/assistant/threads/{id}.
func (s *Service) RenameAssistantThread(w http.ResponseWriter, r *http.Request, owner, id string) {
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Thread not found")
		return
	}
	var in struct{ Title string }
	if !core.Decode(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || !ValidThreadTitle(in.Title) {
		core.Fail(w, 400, "Enter a title up to 120 characters")
		return
	}
	var thread Thread
	err := s.deps.DB.QueryRow(r.Context(), `UPDATE assistant_threads SET title=$3,updated_at=now()
 WHERE owner=$1 AND id=$2 RETURNING id,title,coalesce(project::text,'')`, owner, id, in.Title).Scan(&thread.ID, &thread.Title, &thread.Project)
	if !ThreadError(w, err) {
		core.Encode(w, 200, thread)
	}
}

// DeleteAssistantThread serves DELETE /api/assistant/threads/{id}.
func (s *Service) DeleteAssistantThread(w http.ResponseWriter, r *http.Request, owner, id string) {
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Thread not found")
		return
	}
	tag, err := s.deps.DB.Exec(r.Context(), `DELETE FROM assistant_threads WHERE owner=$1 AND id=$2`, owner, id)
	if err == nil && tag.RowsAffected() == 0 {
		err = pgx.ErrNoRows
	}
	if !ThreadError(w, err) {
		core.Encode(w, 200, true)
	}
}

// ResolveAssistantThread resolves or creates an assistant thread while adopting legacy untagged home_turns.
func (s *Service) ResolveAssistantThread(ctx context.Context, owner, id, title, project string) (Thread, error) {
	var thread Thread
	if id == "new" {
		return InsertAssistantThread(ctx, s.deps.DB, owner, title, project)
	}
	if id != "" {
		err := s.deps.DB.QueryRow(ctx, `SELECT id,title,coalesce(project::text,'') FROM assistant_threads WHERE owner=$1 AND id=$2`, owner, id).
			Scan(&thread.ID, &thread.Title, &thread.Project)
		return thread, err
	}

	// Serialize implicit thread creation and adoption of writes from pre-thread clients.
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return thread, err
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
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
			thread, err = InsertAssistantThread(ctx, tx, owner, "Conversation", "")
		case title != "":
			thread, err = InsertAssistantThread(ctx, tx, owner, title, project)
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

// RequestAssistantThread resolves the thread query parameter for turn listing/clearing endpoints.
func (s *Service) RequestAssistantThread(w http.ResponseWriter, r *http.Request, owner string) (Thread, bool) {
	id := r.URL.Query().Get("thread")
	if id != "" && !core.UUIDRE.MatchString(id) {
		core.Fail(w, 400, "Choose a valid thread")
		return Thread{}, false
	}
	thread, err := s.ResolveAssistantThread(r.Context(), owner, id, "", "")
	return thread, !ThreadError(w, err)
}

// PromoteHomeTurn serves POST /api/assistant/turns/{turn}/promote.
func (s *Service) PromoteHomeTurn(w http.ResponseWriter, r *http.Request, owner, rawTurnID string) {
	turnID, err := strconv.ParseInt(rawTurnID, 10, 64)
	if err != nil || turnID <= 0 {
		core.Fail(w, 404, "Conversation turn not found")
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
	if r.ContentLength != 0 && !core.Decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	var question, answer, threadID, threadTitle, threadProject string
	err = s.deps.DB.QueryRow(ctx, `SELECT h.question,coalesce(h.reply->>'answer',''),t.id::text,t.title,coalesce(t.project::text,'')
 FROM home_turns h JOIN assistant_threads t ON (t.owner,t.id)=(h.owner,h.thread_id)
 WHERE h.owner=$1 AND h.id=$2`, owner, turnID).Scan(&question, &answer, &threadID, &threadTitle, &threadProject)
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 404, "Conversation turn not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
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
	primary, status, err := s.deps.Memory.CaptureUserKnowledge(ctx, owner, toKnowledgeCaptureInput(statement, title, category, kind, project, "home_promote", "home/promote", "user", threadID, turnID))
	if err != nil {
		if status >= 500 {
			core.Internal(w, err)
			return
		}
		core.Fail(w, status, err.Error())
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
		if len(answer) > 3000 {
			end := 3000
			for !utf8.RuneStart(answer[end]) {
				end--
			}
			answer = answer[:end]
		}
		assistantNote, aStatus, aErr := s.deps.Memory.CaptureUserKnowledge(ctx, owner, toKnowledgeCaptureInput(answer, "Assistant reply (unconfirmed)", "semantic", "fact", project, "home_promote", "home/promote/assistant", "assistant", threadID, turnID))
		if aErr != nil {
			if aStatus >= 500 {
				core.Internal(w, aErr)
				return
			}
			core.Fail(w, aStatus, aErr.Error())
			return
		}
		out["assistantMemory"] = json.RawMessage(assistantNote.Raw)
	}
	core.Encode(w, 200, out)
}

// HomeTurns serves GET /api/assistant/turns.
func (s *Service) HomeTurns(w http.ResponseWriter, r *http.Request, owner string) {
	thread, ok := s.RequestAssistantThread(w, r, owner)
	if !ok {
		return
	}
	rows, err := s.deps.DB.Query(r.Context(), `SELECT id,question,reply FROM (SELECT id,question,reply FROM home_turns WHERE owner=$1 AND thread_id=nullif($2,'')::uuid ORDER BY id DESC LIMIT 20) t ORDER BY id`, owner, thread.ID)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer rows.Close()
	turns := []storedTurn{}
	for rows.Next() {
		var item storedTurn
		var raw []byte
		if err := rows.Scan(&item.ID, &item.Question, &raw); err != nil {
			core.Internal(w, err)
			return
		}
		if err := json.Unmarshal(raw, &item.Reply); err != nil {
			core.Internal(w, err)
			return
		}
		turns = append(turns, item)
	}
	if rows.Err() != nil {
		core.Internal(w, rows.Err())
		return
	}
	var wfIDs []string
	seenWF := map[string]bool{}
	for _, t := range turns {
		if t.Reply.Workflow != "" && !seenWF[t.Reply.Workflow] {
			seenWF[t.Reply.Workflow] = true
			wfIDs = append(wfIDs, t.Reply.Workflow)
		}
	}
	if len(wfIDs) > 0 {
		wrows, werr := s.deps.DB.Query(r.Context(), `WITH RECURSIVE chain(root, id, depth) AS (
 SELECT id, id, 0 FROM workflows WHERE owner=$1 AND id=ANY($2::uuid[])
 UNION ALL
 SELECT c.root, w.id, c.depth+1 FROM chain c JOIN workflows w ON w.owner=$1 AND w.replaces=c.id WHERE c.depth < 20
)
SELECT DISTINCT ON (root) root::text, id::text FROM chain ORDER BY root, depth DESC`, owner, wfIDs)
		if werr == nil {
			latest := map[string]string{}
			for wrows.Next() {
				var root, id string
				if wrows.Scan(&root, &id) == nil {
					latest[root] = id
				}
			}
			wrows.Close()
			for i := range turns {
				if next := latest[turns[i].Reply.Workflow]; next != "" {
					turns[i].Reply.Workflow = next
				}
			}
		}
	}
	core.Encode(w, 200, turns)
}

// ClearHomeTurns serves DELETE /api/assistant/turns.
func (s *Service) ClearHomeTurns(w http.ResponseWriter, r *http.Request, owner string) {
	thread, ok := s.RequestAssistantThread(w, r, owner)
	if !ok {
		return
	}
	if _, err := s.deps.DB.Exec(r.Context(), `DELETE FROM home_turns WHERE owner=$1 AND thread_id=nullif($2,'')::uuid`, owner, thread.ID); err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, true)
}

// AcquireHomeRequest serializes concurrent requests carrying the same owner and requestID.
func (s *Service) AcquireHomeRequest(ctx context.Context, owner, requestID string) (func(), error) {
	gate := s.deps.Flights
	if gate == nil {
		gate = NewFlightGate()
		s.deps.Flights = gate
	}
	key := owner + "\x00" + requestID
	for {
		gate.mu.Lock()
		existing := gate.flights[key]
		if existing == nil {
			flight := &RequestFlight{Done: make(chan struct{})}
			gate.flights[key] = flight
			gate.mu.Unlock()
			return func() {
				gate.mu.Lock()
				if gate.flights[key] == flight {
					delete(gate.flights, key)
				}
				gate.mu.Unlock()
				close(flight.Done)
			}, nil
		}
		gate.mu.Unlock()
		select {
		case <-existing.Done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// FindHomeTurnByRequest looks up a persisted Home turn by owner and idempotency requestID.
func (s *Service) FindHomeTurnByRequest(ctx context.Context, owner, requestID string) (string, int64, Thread, Reply, bool, error) {
	var question string
	var turnID int64
	var thread Thread
	var raw []byte
	err := s.deps.DB.QueryRow(ctx, `SELECT h.question,h.id,t.id,t.title,coalesce(t.project::text,''),h.reply
 FROM home_turns h JOIN assistant_threads t ON (t.owner,t.id)=(h.owner,h.thread_id)
 WHERE h.owner=$1 AND h.reply->>'request_id'=$2 ORDER BY h.id DESC LIMIT 1`, owner, requestID).
		Scan(&question, &turnID, &thread.ID, &thread.Title, &thread.Project, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, Thread{}, Reply{}, false, nil
	}
	if err != nil {
		return "", 0, Thread{}, Reply{}, false, err
	}
	var reply Reply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return "", 0, Thread{}, Reply{}, false, err
	}
	reply.TurnID = turnID
	reply.Thread = &thread
	return question, turnID, thread, reply, true, nil
}

// FinishHomeTurn persists a completed Home turn (enforcing idempotent requestID replay) and encodes the HTTP response.
func (s *Service) FinishHomeTurn(w http.ResponseWriter, ctx context.Context, owner string, thread Thread, question string, reply Reply) {
	raw, err := json.Marshal(struct {
		Reply
		HistoryScope     string             `json:"history_scope,omitempty"`
		RequestID        string             `json:"request_id,omitempty"`
		Checklist        *ChecklistFollowup `json:"checklist_followup,omitempty"`
		ForgetChoices    []string           `json:"forget_choices,omitempty"`
		CitationVersions map[string]string  `json:"citation_versions,omitempty"`
	}{reply, reply.HistoryScope, reply.RequestID, reply.Checklist, reply.ForgetChoices, reply.CitationVersions})
	if err != nil {
		core.Internal(w, err)
		return
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if reply.RequestID != "" {
		if err = core.LockOwner(ctx, tx, owner); err != nil {
			core.Internal(w, err)
			return
		}
		var existingID int64
		var existingRaw []byte
		var existingQuestion string
		var existingThread Thread
		findErr := tx.QueryRow(ctx, `SELECT h.question,h.id,t.id,t.title,coalesce(t.project::text,''),h.reply
 FROM home_turns h JOIN assistant_threads t ON (t.owner,t.id)=(h.owner,h.thread_id)
 WHERE h.owner=$1 AND h.reply->>'request_id'=$2 ORDER BY h.id DESC LIMIT 1`, owner, reply.RequestID).
			Scan(&existingQuestion, &existingID, &existingThread.ID, &existingThread.Title, &existingThread.Project, &existingRaw)
		if findErr == nil {
			if existingQuestion != question {
				core.Fail(w, 409, "Request ID was already used for a different Home turn")
				return
			}
			var existingReply Reply
			if err = json.Unmarshal(existingRaw, &existingReply); err != nil {
				core.Internal(w, err)
				return
			}
			existingReply.TurnID = existingID
			existingReply.Thread = &existingThread
			if err = tx.Commit(ctx); err != nil {
				core.Internal(w, err)
				return
			}
			core.Encode(w, 200, existingReply)
			return
		} else if !errors.Is(findErr, pgx.ErrNoRows) {
			core.Internal(w, findErr)
			return
		}
	}
	err = tx.QueryRow(ctx, `WITH touched AS (
 UPDATE assistant_threads SET updated_at=now() WHERE owner=$1 AND id=$2 RETURNING id,title,project
 ), saved AS (
 INSERT INTO home_turns(owner,thread_id,question,reply) SELECT $1,id,$3,$4::jsonb FROM touched RETURNING id
 ) SELECT saved.id,touched.title,coalesce(touched.project::text,'') FROM saved,touched`,
		owner, thread.ID, question, raw).Scan(&reply.TurnID, &thread.Title, &thread.Project)
	if ThreadError(w, err) {
		return
	}
	_, err = tx.Exec(ctx, `DELETE FROM home_turns WHERE owner=$1 AND thread_id=$2 AND id IN (
 SELECT id FROM home_turns WHERE owner=$1 AND thread_id=$2 ORDER BY id DESC OFFSET 30)`, owner, thread.ID)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	reply.Thread = &thread
	core.Encode(w, 200, reply)
}

func validateHomeTurnInput(in *Input) bool {
	in.Message = strings.TrimSpace(in.Message)
	in.Project = strings.ToLower(in.Project)
	in.Title = strings.TrimSpace(in.Title)
	in.RequestID = strings.TrimSpace(in.RequestID)
	if in.Thread == "" {
		in.Thread = in.ThreadID
	}
	if in.Thread != "" && in.Thread != "new" && !core.UUIDRE.MatchString(in.Thread) ||
		in.Project != "" && !core.UUIDRE.MatchString(in.Project) || !ValidThreadTitle(in.Title) ||
		len(in.RequestID) > 120 || strings.ContainsFunc(in.RequestID, unicode.IsControl) {
		return false
	}
	return true
}

var _ = tools.WorkflowInput{}
