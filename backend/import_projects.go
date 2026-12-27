package main

import (
	"net/http"

	"continuum/internal/core"
)

const activeRelationship = core.ActiveRelationship

func (a *app) importProjects(w http.ResponseWriter, r *http.Request) {
	a.mem().ImportProjects(w, r, uid(r))
}

func (a *app) entityRelated(w http.ResponseWriter, r *http.Request) {
	a.mem().EntityRelated(w, r, uid(r), sqlID(r))
}

func (a *app) projectTimeline(w http.ResponseWriter, r *http.Request) {
	a.mem().ProjectTimeline(w, r, uid(r), sqlID(r))
}

func (a *app) correctImportProject(w http.ResponseWriter, r *http.Request) {
	a.mem().CorrectImportProject(w, r, uid(r), sqlID(r))
}

func (a *app) agentContributions(w http.ResponseWriter, r *http.Request) {
	a.mem().AgentContributions(w, r, uid(r))
}
