package tools

import (
	"encoding/json"
	"time"

	"continuum/internal/core"
)

// RunRecord captures a persisted action run loaded for execution or reconciliation.
type RunRecord struct {
	ID, Owner, Task, Connection, Tool, State, Hash, Ref string
	Payload                                             Action
	Expires, Started                                    time.Time
	Workflow, ReviewedAccount                           string
	CheckCodingReceipt, Automatic                       bool
}

// RunInput is the request payload for planning or previewing a standalone run.
type RunInput struct {
	Task, Tool, Connection, ParentRun, SourceHash string
	Payload                                       Action
	Preview, StartWork                            bool
}

// RunPreviewResult describes an unpersisted preview of a standalone run.
type RunPreviewResult struct {
	Tool        string `json:"tool"`
	Payload     Action `json:"payload"`
	Connection  string `json:"connection"`
	SourceHash  string `json:"sourceHash"`
	Description string `json:"description"`
	Demo        bool   `json:"demo"`
}

// PlanRunResult returns either a preview or a persisted approval record for a standalone run.
type PlanRunResult struct {
	Preview  *RunPreviewResult
	Prepared core.PreparedRecordResult
}

// RunOutcome summarizes the user-visible verification fields of a run outcome.
type RunOutcome struct {
	Verification string `json:"verification"`
	Summary      string `json:"summary"`
	Error        string `json:"error"`
	URL          string `json:"url"`
}

// RunDetailView carries the full JSON payload and typed status fields for a run lookup.
type RunDetailView struct {
	Raw     map[string]json.RawMessage
	Tool    string
	State   string
	Outcome RunOutcome
}

// WorkflowStepInput represents one proposed step in a multi-step workflow request.
type WorkflowStepInput struct {
	Tool            string `json:"tool"`
	Payload         Action `json:"payload"`
	DurationMinutes int    `json:"durationMinutes,omitempty"`
	DependsOn       []int  `json:"dependsOn"`
}

// WorkflowInput is the request payload for preparing a workflow proposal.
type WorkflowInput struct {
	Goal, Task, Source, Restore, Replaces, Suggestion string
	ProjectReview                                     bool
	Project, Checklist, CalendarTiming                string
	Steps                                             []WorkflowStepInput
}

// WorkflowProjectEvidence seals project-review evidence versions for approval verification.
type WorkflowProjectEvidence struct {
	Project   string
	Sources   map[string]string
	Tasks     map[string]string `json:",omitempty"`
	Decisions map[string]string `json:",omitempty"`
}

// WorkflowSeal binds an individual workflow step to its sealed payload hash and dependencies.
type WorkflowSeal struct {
	ID, Tool, Connection, Hash string
	Position                   int
	DependsOn                  []int  `json:",omitempty"`
	Account                    string `json:"Account,omitempty"`
}

// WorkflowPlan represents the canonical sealed plan used to compute and verify workflowHash.
type WorkflowPlan struct {
	ID, Goal, Task, Source, SourceHash, Completion, Replaces string
	DAG                                                      bool `json:",omitempty"`
	TaskVersion                                              *time.Time
	Version                                                  int
	Steps                                                    []WorkflowSeal
	ProjectEvidence                                          *WorkflowProjectEvidence `json:",omitempty"`
}

// WorkflowHomeReplay pins Home context versions across checklist clarification turns.
type WorkflowHomeReplay struct {
	Versions                               map[string]string
	Scope, Question, RecentEntity, Project string
}

// PreparedWorkflowStep pairs a validated step with its resolved connection ID and account.
type PreparedWorkflowStep struct {
	Spec       WorkflowStepInput
	Connection string
	Account    string
}

// WorkflowPreparation carries caller origin metadata into workflow planning.
type WorkflowPreparation struct {
	Started        time.Time
	ReadVersions   map[string]string
	Project        string
	ThreadProject  string
	Calls          int
	Tokens         *int
	ManualApproval bool
	HomeReplay     *WorkflowHomeReplay
}

// WorkflowDetailStepPayload holds the repository subset read by Home status lookups.
type WorkflowDetailStepPayload struct {
	Repository string `json:"repository"`
}

// WorkflowDetailStepOutcome holds the summary fields read by Home status lookups.
type WorkflowDetailStepOutcome struct {
	Verification string `json:"verification"`
	URL          string `json:"url"`
	Summary      string `json:"summary"`
	Error        string `json:"error"`
}

// WorkflowDetailStep describes a single step inside WorkflowDetailView.
type WorkflowDetailStep struct {
	Tool    string                    `json:"tool"`
	State   string                    `json:"state"`
	Payload WorkflowDetailStepPayload `json:"payload"`
	Outcome WorkflowDetailStepOutcome `json:"outcome"`
}

// WorkflowDetailView carries the full raw JSON and typed step summary for a workflow lookup.
type WorkflowDetailView struct {
	Raw   json.RawMessage      `json:"-"`
	State string               `json:"state"`
	Steps []WorkflowDetailStep `json:"steps"`
}
