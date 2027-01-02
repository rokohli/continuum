package actions

import (
	"context"
	"net/http"
	"time"

	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/memory"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// GmailBase is the Gmail REST API base URL (overridable in tests).
	GmailBase = "https://gmail.googleapis.com/gmail/v1/users/me"
	// CalendarBase is the Google Calendar REST API base URL (overridable in tests).
	CalendarBase = "https://www.googleapis.com/calendar/v3"
	// GHBase is the GitHub REST API base URL (overridable in tests).
	GHBase = "https://api.github.com"
)

// Effect carries the verified provider reference, structured receipt payload, and optional source memory record.
type Effect struct {
	Ref        string
	Result     map[string]any
	Synced     *memory.Source
	AfterState func(ctx context.Context, tx pgx.Tx, finalState string) error
}

// SyncBatch holds synchronized provider records and cursor checkpoints returned by a connector sync.
type SyncBatch struct {
	Sources []memory.Source
	Cursor  map[string]string
	Reset   []string
	More    bool
	Warning string
}

// Connector abstracts provider-specific sync and source-option listing.
type Connector interface {
	Sync(context.Context, core.Connection, string) (SyncBatch, error)
	Options(context.Context, core.Connection, string) ([]SourceOption, error)
}

// SourceOption represents a selectable mailbox, calendar, or repository option for a connection.
type SourceOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FileFactAt captures an extracted project note fact with byte offsets in a Markdown document.
type FileFactAt struct {
	Start, End int
	Fact       memory.ImportFact
}

// Deps supplies external database, HTTP, token, memory, file/import, and execution collaborators to actions.
type Deps struct {
	DB               *pgxpool.Pool
	Client           *http.Client
	Memory           *memory.Service
	LoadSettings     func(ctx context.Context, owner string) (core.Settings, error)
	LoadConnection   func(ctx context.Context, owner, id string) (core.Connection, error)
	AccessToken      func(ctx context.Context, c core.Connection) (string, error)
	LocalChatModel   func(ctx context.Context) (string, error)
	LocalModel       func(ctx context.Context, model string) error
	ModelRequest     func(ctx context.Context, endpoint, apiKey string, payload, out any) error
	HomeValidateStep func(goal, tool string, p tools.Action) string

	// Cross-domain execengine collaborators wired in package main without package cycles.
	SealCodingAction          func(ctx context.Context, owner string, p *tools.Action, demo bool) (int, error)
	SealCodingApplyAction     func(ctx context.Context, owner string, p *tools.Action, demo bool) (int, error)
	CodingApprovalOverlaps    func(ctx context.Context, tx pgx.Tx, owner, id string, workflow bool) (bool, error)
	VerifyCodingArtifact      func(runID, repo, expectedBase string, result map[string]any) (core.CodingArtifact, string, error)
	SealedCodingSnapshot      func(base, agent, model, wireModel string) bool
	SealedCodingApplySnapshot func(p tools.Action) bool
	CodingRecoveryAllowed     func(owner string, payload tools.Action) bool
	ValidateCodingWorkflowDAG func(steps []tools.WorkflowStepInput) (bool, int, error)
	HasWorkflowCycle          func(n int, deps [][]int) bool
	QueueWorkflowEntrySteps   func(ctx context.Context, tx pgx.Tx, owner string, plan tools.WorkflowPlan, data any) error
	AdvanceWorkflow           func(ctx context.Context, tx pgx.Tx, r tools.RunRecord) error
	PropagateWorkflowStop     func(ctx context.Context, tx pgx.Tx, r tools.RunRecord, terminalState string) error
	RecordCodingRunHandoff    func(ctx context.Context, tx pgx.Tx, r tools.RunRecord, result map[string]any) error
	RecordCodingApplyMemory     func(ctx context.Context, tx pgx.Tx, r tools.RunRecord, result map[string]any) error
	RedactComputerUseText       func(raw string) string
	ValidateBrowserSubmitProp   func(ctx context.Context, owner string, p *tools.Action) (int, string)
	ValidateBrowserSubmitApprov func(ctx context.Context, tx pgx.Tx, owner, id string, p tools.Action) (int, string)
	ResumeBrowserTakeover       func(ctx context.Context, tx pgx.Tx, owner, id, tool string, p tools.Action, until time.Time) (string, string, int, string)
	ReconcileBrowserRun         func(ctx context.Context, tx pgx.Tx, owner, id, tool string, p tools.Action) (string, string, int, string)
	BrowserSpoolConfigured      func() bool

	// File permission/snapshot collaborators from execengine.
	ValidActionPath      func(name string, directory bool) bool
	FileReadable         func(c core.Connection, name string) bool
	FileWritable         func(c core.Connection, name string, destructive bool) bool
	PrepareFileAction    func(c core.Connection, tool string, p tools.Action) (tools.Action, error)
	ValidateApprovedFiles func(ctx context.Context, tx pgx.Tx, owner, workflow string) error
	InspectActionFile    func(name string) (core.FileSnapshot, error)
	RestoreFileProposal  func(ctx context.Context, owner, id string, c core.Connection) (tools.Action, error)

	// Note and import extraction helpers (until Batch 4 modularizes imports).
	ReadFileNote                func(body string) *memory.FileNote
	NoteFrontmatter             func(body string) (map[string][]string, string)
	ProjectNoteFacts            func(body, project, mode string) []FileFactAt
	SplitProjectNoteSections    func(body string, facts []FileFactAt, size int) []string
	ExplicitImportProject       func(text string) string
	ExplicitImportProjectStatus func(text string) (string, bool)
	LinkImportProject           func(ctx context.Context, tx pgx.Tx, owner, sourceID, project, relationship string) error
	RuleImportFacts             func(role, body, contextText string) []memory.ImportFact
	StoreImportFact             func(ctx context.Context, tx pgx.Tx, owner, sourceID, modelID string, f memory.ImportFact, origin string) error
	EnqueueEmbedJob             func(ctx context.Context, tx pgx.Tx, owner, connID string) error
}

// Service owns personal-action planning, reconciliation, workflows, provider connectors, and file indexing.
type Service struct {
	deps Deps
}

// New constructs an actions Service with the supplied dependencies.
func New(deps Deps) *Service {
	return &Service{deps: deps}
}

// ToExecOutcome converts an actions Effect to an execengine StepOutcome.
func ToExecOutcome(e Effect) execengine.StepOutcome {
	return execengine.StepOutcome{Ref: e.Ref, Result: e.Result, Synced: e.Synced}
}

// FromExecOutcome converts an execengine StepOutcome to an actions Effect.
func FromExecOutcome(o execengine.StepOutcome) Effect {
	return Effect{Ref: o.Ref, Result: o.Result, Synced: o.Synced}
}

// Unused time import guard removed cleanly if not needed.
var _ time.Duration
