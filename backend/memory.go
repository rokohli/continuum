package main

import (
	"context"
	"net/http"
	"time"

	"continuum/internal/core"
	"continuum/internal/memory"

	"github.com/jackc/pgx/v5"
)

type source = memory.Source
type metadata = memory.Metadata
type candidate = memory.Candidate
type searchResult = memory.SearchResult
type retrievalMode = memory.RetrievalMode
type searchMetrics = memory.SearchMetrics
type memorySearchInput = memory.SearchInput
type memorySearchResult = memory.SearchResponse
type knowledgeCaptureInput = memory.KnowledgeCaptureInput
type capturedKnowledge = memory.CapturedKnowledge
type fileNote = memory.FileNote
type importFact = memory.ImportFact

const (
	memoryProjectionVersion    = memory.MemoryProjectionVersion
	maxKnowledgeStatementBytes = memory.MaxKnowledgeStatementBytes
)

func truncate(s string, n int) string { return core.Truncate(s, n) }

var (
	words             = memory.WordsRE
	issueReference    = memory.IssueReferenceRE
	decision          = memory.DecisionRE
	promise           = memory.PromiseRE
	databaseTopic     = memory.DatabaseTopicRE
	importProject     = memory.ImportProjectRE
	projectName       = memory.ProjectNameRE
	preferenceLine    = memory.PreferenceLineRE
	committedDecision = memory.CommittedDecisionRE
	mailRequest       = memory.MailRequestRE
)

func sourceExcluded(title, body string, terms []string) bool {
	return memory.SourceExcluded(title, body, terms)
}
func actionMailBody(body string) string            { return memory.ActionMailBody(body) }
func firstMailRequest(body, subject string) string { return memory.FirstMailRequest(body, subject) }
func classifyTask(text string) string              { return memory.ClassifyTask(text) }
func dueDate(body string, at time.Time, zone string) *time.Time {
	return memory.DueDate(body, at, zone)
}
func discover(s source, zone string) *candidate { return memory.Discover(s, zone) }
func ingest(ctx context.Context, tx pgx.Tx, owner, connection, provider, zone string, s source) error {
	return memory.Ingest(ctx, tx, owner, connection, provider, zone, s, ingestFileFacts)
}
func removeSources(ctx context.Context, tx pgx.Tx, owner, conn, remote string) error {
	return memory.RemoveSources(ctx, tx, owner, conn, remote)
}
func prune(ctx context.Context, tx pgx.Tx, owner string) error {
	return memory.Prune(ctx, tx, owner)
}
func demoVector(text string) []float32        { return memory.DemoVector(text) }
func vectorString(v []float32) string         { return memory.VectorString(v) }
func storeVector(ctx context.Context, tx pgx.Tx, owner, id, hash, model string, v []float32) error {
	return memory.StoreVector(ctx, tx, owner, id, hash, model, v)
}
func forgetMemoryTx(ctx context.Context, tx pgx.Tx, owner, id string) (int64, error) {
	return memory.ForgetMemoryTx(ctx, tx, owner, id)
}

func (a *app) search(w http.ResponseWriter, r *http.Request) {
	a.searchMemory(w, r, retrievalMode{})
}

func (a *app) searchMemory(w http.ResponseWriter, r *http.Request, mode retrievalMode) {
	var p memorySearchInput
	if !decode(w, r, &p) {
		return
	}
	res, quick, svcErr := a.mem().SearchMemory(r.Context(), uid(r), mode, p)
	if svcErr != nil {
		writeServiceError(w, svcErr)
		return
	}
	if quick != nil {
		encode(w, 200, quick)
		return
	}
	encode(w, 200, res)
}

func (a *app) SearchMemory(ctx context.Context, owner string, mode retrievalMode, p memorySearchInput) (memorySearchResult, *assistantReply, *serviceError) {
	res, quick, svcErr := a.mem().SearchMemory(ctx, owner, mode, p)
	if svcErr != nil {
		return res, nil, svcErr
	}
	if reply, ok := quick.(*assistantReply); ok {
		return res, reply, nil
	}
	return res, nil, nil
}

func (a *app) memoryList(w http.ResponseWriter, r *http.Request) {
	a.mem().MemoryList(w, r, uid(r))
}

func (a *app) entities(w http.ResponseWriter, r *http.Request) {
	a.mem().Entities(w, r, uid(r))
}

func (a *app) captureUserKnowledge(ctx context.Context, owner string, in knowledgeCaptureInput) (capturedKnowledge, int, error) {
	return a.mem().CaptureUserKnowledge(ctx, owner, in)
}

func (a *app) embedCapturedSource(ctx context.Context, owner, sourceID, contentHash, text string) {
	a.mem().EmbedCapturedSource(ctx, owner, sourceID, contentHash, text)
}

func (a *app) createPreference(w http.ResponseWriter, r *http.Request) {
	a.mem().CreatePreference(w, r, uid(r))
}

func (a *app) correctMemory(w http.ResponseWriter, r *http.Request) {
	a.mem().CorrectMemory(w, r, uid(r), sqlID(r))
}

func (a *app) deleteMemory(w http.ResponseWriter, r *http.Request) {
	a.mem().DeleteMemory(w, r, uid(r), sqlID(r))
}

func (a *app) deleteSource(w http.ResponseWriter, r *http.Request) {
	a.mem().DeleteSource(w, r, uid(r), sqlID(r))
}
