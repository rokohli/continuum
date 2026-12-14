package main

import (
	"encoding/json"
	"errors"
	"time"
)

type codingEvent struct {
	Stage   string `json:"stage"`
	Phase   string `json:"phase"`
	Summary string `json:"summary"`
	At      string `json:"at,omitempty"`
}

func normalizeCodingEvent(line string) (codingEvent, error) {
	var input struct{ Stage, Phase, At string }
	if err := json.Unmarshal([]byte(line), &input); err != nil {
		return codingEvent{}, errors.New("invalid coding event")
	}
	event := codingEvent{Stage: input.Stage}
	if at, err := time.Parse(time.RFC3339Nano, input.At); err == nil {
		event.At = at.UTC().Format(time.RFC3339Nano)
	}
	running := "Running coding agent"
	switch input.Phase {
	case "Running Codex", "Running Claude Code", "Running Antigravity", "Running Grok":
		running = input.Phase
	}
	switch input.Stage {
	case "routing":
		event.Phase, event.Summary = "Choosing an approved agent", "Using the approved fallback agent."
	case "sandbox":
		event.Phase, event.Summary = "Preparing isolated workspace", "Preparing a workspace from the approved commit."
	case "provider_started":
		event.Phase, event.Summary = running, "The coding agent started."
	case "command", "tool", "file_change":
		event.Phase, event.Summary = running, "The coding agent is working in the isolated workspace."
	case "usage":
		event.Phase, event.Summary = running, "The coding agent reported usage."
	case "diff_ready":
		event.Phase, event.Summary = "Collecting changes and report", "Checking changes in the isolated workspace."
	case "report_ready":
		event.Phase, event.Summary = "Report ready", "The report and available changes are ready for review."
	case "error":
		event.Phase, event.Summary = "Agent reported an error", "See the run outcome for next steps."
	default:
		// Keep one database row per line so polling can resume by event count.
		event.Stage, event.Phase, event.Summary = "provider_update", running, "The coding agent reported progress."
	}
	return event, nil
}
