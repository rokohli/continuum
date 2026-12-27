package main

import (
	"net/http"

	"continuum/internal/memory"
)

type competingDecision = memory.CompetingDecision

func (a *app) decisionResolution(w http.ResponseWriter, r *http.Request) {
	a.mem().DecisionResolution(w, r, uid(r), sqlID(r))
}
