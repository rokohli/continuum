package main

import (
	"context"
	"net/http"

	"continuum/internal/core"
	"continuum/internal/execengine"

	"github.com/jackc/pgx/v5"
)

const computerUseCredentialMode = execengine.ComputerUseCredentialMode

type computerUsePolicy = core.ComputerUsePolicy
type computerUseHost = core.ComputerUseHost
type computerUseActionRequest = core.ComputerUseActionRequest
type computerUseGateResult = core.ComputerUseGateResult

func defaultComputerUsePolicy() computerUsePolicy       { return execengine.DefaultComputerUsePolicy() }
func isComputerUseTool(tool string) bool               { return core.IsComputerUseTool(tool) }
func redactComputerUseText(raw string) string          { return execengine.RedactComputerUseText(raw) }
func redactComputerUseMap(in map[string]string) map[string]string {
	return execengine.RedactComputerUseMap(in)
}
func isLoopbackHostname(host string) bool                 { return execengine.IsLoopbackHostname(host) }
func isBlockedNetworkHost(host string) bool               { return execengine.IsBlockedNetworkHost(host) }
func normalizeComputerUseOrigin(raw string) (string, bool) { return execengine.NormalizeComputerUseOrigin(raw) }
func normalizeComputerUseDestinationURL(raw string) (string, string, bool) {
	return execengine.NormalizeComputerUseDestinationURL(raw)
}
func validateComputerUseApp(appID string) (string, bool)    { return execengine.ValidateComputerUseApp(appID) }
func isIsolatedBrowserProfile(profileID string) bool         { return execengine.IsIsolatedBrowserProfile(profileID) }
func validComputerUseTransferName(name string, allowSubdir bool) bool {
	return execengine.ValidComputerUseTransferName(name, allowSubdir)
}
func isComputerUseWriteOp(actionKind, op string) bool {
	return execengine.IsComputerUseWriteOp(actionKind, op)
}
func sealComputerUseAction(req computerUseActionRequest, normalizedDest, resolvedProfile string, policyVersion int) string {
	return execengine.SealComputerUseAction(req, normalizedDest, resolvedProfile, policyVersion)
}

func (a *app) loadComputerUsePolicyTx(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, owner string) (computerUsePolicy, error) {
	return a.exec().LoadComputerUsePolicyTx(ctx, q, owner)
}

func (a *app) computerUsePolicyHandler(w http.ResponseWriter, r *http.Request) {
	a.exec().ComputerUsePolicyHandler(w, r, uid(r))
}

func cancelComputerUseRunsTx(ctx context.Context, tx pgx.Tx, owner, hostID, reason string) error {
	return execengine.CancelComputerUseRunsTx(ctx, tx, owner, hostID, reason)
}

func (a *app) computerUseStop(w http.ResponseWriter, r *http.Request) {
	a.exec().ComputerUseStop(w, r, uid(r))
}

func (a *app) computerUseHosts(w http.ResponseWriter, r *http.Request) {
	a.exec().ComputerUseHosts(w, r, uid(r))
}

func (a *app) computerUseRevokeHost(w http.ResponseWriter, r *http.Request) {
	a.exec().ComputerUseRevokeHost(w, r, uid(r), sqlID(r))
}

func (a *app) evaluateComputerUseGate(ctx context.Context, owner string, req computerUseActionRequest) (int, computerUseGateResult, error) {
	return a.exec().EvaluateComputerUseGate(ctx, owner, req)
}

func (a *app) evaluateComputerUseGateTx(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, owner string, req computerUseActionRequest) (int, computerUseGateResult, error) {
	return a.exec().EvaluateComputerUseGateTx(ctx, q, owner, req)
}

func (a *app) computerUseEvaluate(w http.ResponseWriter, r *http.Request) {
	a.exec().ComputerUseEvaluate(w, r, uid(r))
}
