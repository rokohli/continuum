package main

import (
	"context"
	"net/http"

	"continuum/internal/execengine"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

type workflowDetailStep = tools.WorkflowDetailStep
type workflowDetailView = tools.WorkflowDetailView

func (a *app) workflows(w http.ResponseWriter, r *http.Request) {
	a.exec().WorkflowsHTTP(w, r, uid(r))
}

func (a *app) workflowDetail(w http.ResponseWriter, r *http.Request) {
	a.exec().WorkflowDetailHTTP(w, r, uid(r), sqlID(r))
}

func (a *app) GetWorkflow(ctx context.Context, owner, id string) (workflowDetailView, *serviceError) {
	return a.exec().GetWorkflow(ctx, owner, id)
}

func (a *app) decideWorkflow(w http.ResponseWriter, r *http.Request) {
	a.exec().DecideWorkflowHTTP(w, r, uid(r), sqlID(r), r.PathValue("decision"))
}

func workflowRetryable(ctx context.Context, tx pgx.Tx, owner, id string) bool {
	return execengine.WorkflowRetryable(ctx, tx, owner, id)
}

func queueWorkflowStep(ctx context.Context, tx pgx.Tx, owner, workflow, id, stage string) error {
	return execengine.QueueWorkflowStep(ctx, tx, owner, workflow, id, stage)
}

func queueWorkflowStepData(ctx context.Context, tx pgx.Tx, owner, workflow, id, stage string, data any) error {
	return execengine.QueueWorkflowStepData(ctx, tx, owner, workflow, id, stage, data)
}

func queueWorkflowEntrySteps(ctx context.Context, tx pgx.Tx, owner string, plan workflowPlan, data any) error {
	return execengine.QueueWorkflowEntrySteps(ctx, tx, owner, plan, data)
}

func (a *app) workflowRunPermission(ctx context.Context, tx pgx.Tx, r runRecord, recovering bool) (bool, error) {
	return a.exec().WorkflowRunPermission(ctx, tx, r, recovering)
}

func workflowRunPermission(ctx context.Context, tx pgx.Tx, r runRecord, recovering bool) (bool, error) {
	return (&app{}).workflowRunPermission(ctx, tx, r, recovering)
}

func workflowReceiptState(completion string) string {
	return execengine.WorkflowReceiptState(completion)
}

func (a *app) advanceWorkflow(ctx context.Context, tx pgx.Tx, r runRecord) error {
	return execengine.AdvanceWorkflow(ctx, tx, r)
}

func (a *app) propagateWorkflowStop(ctx context.Context, tx pgx.Tx, r runRecord, terminalState string) error {
	return execengine.PropagateWorkflowStop(ctx, tx, r, terminalState)
}

func expireWorkflowSteps(ctx context.Context, tx pgx.Tx, r runRecord, queued string) error {
	return execengine.ExpireWorkflowSteps(ctx, tx, r, queued)
}

func fileError(state, message string) (effect, string) {
	out, st := execengine.FileError(state, message)
	return fromExecOutcome(out), st
}

func (a *app) executeFileRun(ctx context.Context, j job, r runRecord) error {
	return a.exec().ExecuteFileRun(ctx, j.toCore(), r)
}

func (a *app) fileRunTransaction(ctx context.Context, tx pgx.Tx, j job, r *runRecord) (bool, error) {
	return a.exec().FileRunTransaction(ctx, tx, j.toCore(), r)
}

func (a *app) workflowSubmitted(ctx context.Context, j job, r runRecord, ref string, accepted bool) error {
	return a.exec().WorkflowSubmitted(ctx, j.toCore(), r, ref, accepted)
}

func updateWorkflowSyncReceipts(ctx context.Context, tx pgx.Tx, c connection, cursor []byte) error {
	return execengine.UpdateWorkflowSyncReceipts(ctx, tx, c, cursor)
}

func (a *app) workflowFocus(w http.ResponseWriter, r *http.Request) {
	a.exec().WorkflowFocusHTTP(w, r, uid(r))
}
