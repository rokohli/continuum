package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"continuum/internal/home"
	"continuum/internal/tools"
)

type homeInput = home.Input
type homeExchange = home.Exchange
type homeForget = home.Forget
type homeReply = home.Reply
type homeChecklistFollowup = home.ChecklistFollowup
type homeChoice = home.Choice
type homeSearchObservation = home.SearchObservation
type homeObservation = home.Observation
type homeProposalContext = home.ProposalContext

const homeSystem = home.HomeSystem

func (a *app) homeTurn(w http.ResponseWriter, r *http.Request) {
	a.home().HomeTurn(w, r, uid(r))
}

func (a *app) homeTurns(w http.ResponseWriter, r *http.Request) {
	a.home().HomeTurns(w, r, uid(r))
}

func (a *app) clearHomeTurns(w http.ResponseWriter, r *http.Request) {
	a.home().ClearHomeTurns(w, r, uid(r))
}

func homeSearchFallback(observations []homeObservation, lastContext *searchContext, message string) (homeReply, bool) {
	return home.HomeSearchFallback(observations, lastContext, message)
}

var homeGateInitMu sync.Mutex

func (a *app) homeGate() *homeFlightGate {
	homeGateInitMu.Lock()
	defer homeGateInitMu.Unlock()
	if a.homeFlights == nil {
		a.homeFlights = home.NewFlightGate()
	}
	return a.homeFlights
}

func (a *app) finishHomeTurn(w http.ResponseWriter, ctx context.Context, owner string, thread assistantThread, question string, reply homeReply) {
	a.home().FinishHomeTurn(w, ctx, owner, thread, question, reply)
}

func homeHistoryScope(state []byte, scope searchContext) string {
	return home.HomeHistoryScope(state, scope)
}

func (a *app) homeCapabilities(ctx context.Context, owner string) (map[string]any, error) {
	return a.home().HomeCapabilities(ctx, owner)
}

func homeStandalone(tool string) bool { return tools.HomeStandalone(tool) }

func (a *app) homeProposal(ctx context.Context, owner, id string) (json.RawMessage, json.RawMessage, error) {
	return a.home().HomeProposal(ctx, owner, id)
}

func homeLocation(zone string) *time.Location { return home.HomeLocation(zone) }

func homeAllowsWriteCapability(use, message string, hasProposal bool, steps []workflowStepInput, hasObservations bool) bool {
	return home.HomeAllowsWriteCapability(use, message, hasProposal, steps, hasObservations)
}

func homeExplicitRepos(message string) []string { return home.HomeExplicitRepos(message) }

func (a *app) homeMatchesThreadProject(ctx context.Context, owner, candidate, threadProject string) (bool, error) {
	return a.home().HomeMatchesThreadProject(ctx, owner, candidate, threadProject)
}

func homeValidateStepAction(message, tool string, p action, allowRevise bool, prior homeProposalContext) string {
	return home.HomeValidateStepAction(message, tool, p, allowRevise, prior)
}

func (a *app) findForgetCandidates(ctx context.Context, owner, query, projectID string) ([]homeForget, error) {
	return a.home().FindForgetCandidates(ctx, owner, query, projectID)
}

func homeCalculate(operation, left, right string) (string, error) {
	return home.HomeCalculate(operation, left, right)
}

func homeSchema() map[string]any { return tools.HomeSchema() }

func homeMessages(data map[string]any) ([]map[string]string, error) {
	return home.HomeMessages(data)
}
