package main

import (
	"context"
	"net/http"
	"time"

	"continuum/internal/core"
	"continuum/internal/execengine"

	"github.com/jackc/pgx/v5"
)

func codingOwner(owner string) bool       { return execengine.CodingOwner(owner) }
func codingSpool() string                 { return execengine.CodingSpool() }
func codingRepos() []string               { return execengine.CodingRepos() }
func allowedCodingRepo(repo string) bool  { return execengine.AllowedCodingRepo(repo) }

type codingRunnerProvider = core.CodingRunnerProvider
type codingRegistry = core.CodingRegistry
type codingArtifact = core.CodingArtifact

func sealedCodingSnapshot(base, agent, model, wireModel string) bool {
	return execengine.SealedCodingSnapshot(base, agent, model, wireModel)
}
func sealedCodingApplySnapshot(p action) bool { return execengine.SealedCodingApplySnapshot(p) }

func verifyCodingOutcomeArtifact(runID, repo, expectedBase string, result map[string]any) (codingArtifact, string, error) {
	return execengine.VerifyCodingOutcomeArtifact(runID, repo, expectedBase, result)
}

func (a *app) loadVerifiedCodingArtifact(ctx context.Context, owner, sourceRunID, expectedRepo string) (string, string, string, codingArtifact, []string, error) {
	return a.exec().LoadVerifiedCodingArtifact(ctx, owner, sourceRunID, expectedRepo)
}

func loadCodingRegistry() codingRegistry { return execengine.LoadCodingRegistry() }

func bindCodingSnapshot(p *action, registry codingRegistry, history map[[2]string]codingProviderStatus) error {
	return execengine.BindCodingSnapshot(p, registry, history)
}

func (a *app) codingHistory(ctx context.Context, owner, intent string) (map[[2]string]codingProviderStatus, error) {
	return a.exec().CodingHistory(ctx, owner, intent)
}

func codingAgentInfo(agent string) (provider, label string, ok bool) {
	return execengine.CodingAgentInfo(agent)
}

func stringFieldList(raw any, limit int) []string {
	return execengine.StringFieldList(raw, limit)
}

func (a *app) recordCodingRunHandoff(ctx context.Context, tx pgx.Tx, r runRecord, result map[string]any) error {
	return a.exec().RecordCodingRunHandoff(ctx, tx, r, result)
}

func (a *app) codingHandoffs(ctx context.Context, owner, repository, prompt string) (string, error) {
	return a.exec().CodingHandoffs(ctx, owner, repository, prompt)
}

func (a *app) sealCodingAction(ctx context.Context, owner string, p *action, demo bool) (int, error) {
	return a.exec().SealCodingAction(ctx, owner, p, demo)
}

func (a *app) sealCodingApplyAction(ctx context.Context, owner string, p *action, demo bool) (int, error) {
	return a.exec().SealCodingApplyAction(ctx, owner, p, demo)
}

func codingApprovalOverlaps(ctx context.Context, tx pgx.Tx, owner, id string, workflow bool) (bool, error) {
	return execengine.CodingApprovalOverlaps(ctx, tx, owner, id, workflow)
}

func (a *app) codingInfo(w http.ResponseWriter, r *http.Request) {
	a.exec().CodingInfo(w, r, uid(r))
}

func atomicFile(path string, payload []byte) error { return execengine.AtomicFile(path, payload) }

func (a *app) executeCoding(ctx context.Context, j job, r runRecord) (effect, string, error) {
	out, state, err := a.exec().ExecuteCoding(ctx, j.toCore(), r)
	return fromExecOutcome(out), state, err
}

func (a *app) executeCodingApply(ctx context.Context, j job, r runRecord) (effect, string, error) {
	out, state, err := a.exec().ExecuteCodingApply(ctx, j.toCore(), r)
	return fromExecOutcome(out), state, err
}

func (a *app) dispatchCoding(ctx context.Context, j job, r runRecord, path string) (time.Time, string, error) {
	return a.exec().DispatchCoding(ctx, j.toCore(), r, path)
}

func (a *app) dispatchCodingRequest(ctx context.Context, j job, r runRecord, path string, envelope map[string]any) (time.Time, string, error) {
	return a.exec().DispatchCodingRequest(ctx, j.toCore(), r, path, envelope)
}

func readCodingReceipt(dir string, r runRecord) (effect, string, error) {
	out, state, err := execengine.ReadCodingReceipt(dir, r)
	return fromExecOutcome(out), state, err
}

func readCodingApplyReceipt(dir string, r runRecord) (effect, string, error) {
	out, state, err := execengine.ReadCodingApplyReceipt(dir, r)
	return fromExecOutcome(out), state, err
}

func (a *app) recordCodingApplyMemory(ctx context.Context, tx pgx.Tx, r runRecord, result map[string]any) error {
	return execengine.RecordCodingApplyMemory(ctx, tx, r, result)
}
