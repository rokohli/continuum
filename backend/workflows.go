package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"continuum/internal/actions"
	"continuum/internal/execengine"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

type workflowStepInput = tools.WorkflowStepInput
type workflowInput = tools.WorkflowInput
type workflowPlan = tools.WorkflowPlan
type workflowProjectEvidence = tools.WorkflowProjectEvidence
type workflowSeal = tools.WorkflowSeal
type workflowContext = actions.WorkflowContext
type workflowHomeReplay = tools.WorkflowHomeReplay
type preparedWorkflowStep = tools.PreparedWorkflowStep
type workflowPreparation = tools.WorkflowPreparation

func workflowAllowed(tool string) bool { return tools.WorkflowAllowed(tool) }

func (a *app) workflowConnection(ctx context.Context, owner, provider string) (connection, error) {
	return a.actions().WorkflowConnection(ctx, owner, provider)
}

func (a *app) workflowEvidence(ctx context.Context, owner string, req workflowInput) (workflowContext, error) {
	return a.actions().WorkflowEvidence(ctx, owner, req)
}

func (a *app) prepareWorkflow(w http.ResponseWriter, r *http.Request) {
	a.actions().PrepareWorkflowHTTP(w, r, uid(r))
}

func (a *app) PrepareWorkflow(ctx context.Context, owner string, req workflowInput, origin workflowPreparation) (preparedRecordResult, *serviceError) {
	return a.actions().PrepareWorkflow(ctx, owner, req, origin)
}

func storeWorkflow(ctx context.Context, tx pgx.Tx, owner string, plan *workflowPlan, evidence workflowContext, steps []preparedWorkflowStep, elapsed time.Duration, calls int, tokens *int) (string, error) {
	return actions.StoreWorkflow(ctx, tx, owner, plan, evidence, steps, elapsed, calls, tokens)
}

func (a *app) prepareWorkflowStep(ctx context.Context, c connection, cfg settings, step workflowStepInput, goal string, evidence workflowContext, restore string) (action, error) {
	return a.actions().PrepareWorkflowStep(ctx, c, cfg, step, goal, evidence, restore)
}

func duplicateWorkflowStep(steps []preparedWorkflowStep, step workflowStepInput) string {
	return actions.DuplicateWorkflowStep(steps, step)
}

func workflowHash(p workflowPlan) string { return actions.WorkflowHash(p) }

func validateCodingWorkflowDAG(steps []workflowStepInput) (bool, int, error) {
	return execengine.ValidateCodingWorkflowDAG(steps)
}

func hasWorkflowCycle(n int, deps [][]int) bool { return execengine.HasWorkflowCycle(n, deps) }

func (a *app) loadWorkflowPlan(ctx context.Context, tx pgx.Tx, owner, id string) (workflowPlan, error) {
	return a.actions().LoadWorkflowPlan(ctx, tx, owner, id)
}

func actionHash(raw []byte, p action) (string, error) { return tools.ActionHash(raw, p) }

func workflowSourceCurrentSQL(ownerParam, workflowParam, hashExpr, alias string) string {
	return actions.WorkflowSourceCurrentSQL(ownerParam, workflowParam, hashExpr, alias)
}

func workflowEvidenceCurrent(ctx context.Context, tx pgx.Tx, owner string, p workflowPlan) (bool, error) {
	return actions.WorkflowEvidenceCurrent(ctx, tx, owner, p)
}

func workflowModelSchema(reviewIDs []string) map[string]any {
	return tools.WorkflowModelSchema(reviewIDs)
}

func (a *app) planningEvidence(ctx context.Context, owner, goal string) (json.RawMessage, error) {
	return a.actions().PlanningEvidence(ctx, owner, goal)
}

func (a *app) suggestWorkflow(ctx context.Context, owner string, cfg settings, goal string, c workflowContext) ([]workflowStepInput, int, *int, error) {
	return a.actions().SuggestWorkflow(ctx, owner, cfg, goal, c)
}
