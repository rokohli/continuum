package main

import (
	"encoding/json"
	"net/http"

	"continuum/internal/memory"
)

type agentHandoff = memory.AgentHandoff

func agentReadSession(r *http.Request) string { return memory.AgentReadSession(r) }

func sanitizeAgentRecords(raw json.RawMessage, defaultState string) json.RawMessage {
	return memory.SanitizeAgentRecords(raw, defaultState)
}

func agentReadEvent(agent, view, scope, project, session string, records ...json.RawMessage) string {
	return memory.AgentReadEvent(agent, view, scope, project, session, records...)
}

func (a *app) agentMemoryGrants(w http.ResponseWriter, r *http.Request) {
	a.mem().AgentMemoryGrants(w, r, uid(r))
}

func (a *app) agentMemoryGrant(w http.ResponseWriter, r *http.Request) {
	a.mem().AgentMemoryGrant(w, r, uid(r), sqlID(r))
}

func (a *app) agentMemory(w http.ResponseWriter, r *http.Request) {
	a.mem().AgentMemory(w, r)
}

func (a *app) reviewAgentContribution(w http.ResponseWriter, r *http.Request) {
	a.mem().ReviewAgentContribution(w, r, uid(r), sqlID(r))
}
