package execengine

import (
	"context"
	"net/http"

	"continuum/internal/core"
	"continuum/internal/memory"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// StepOutcome captures a verified or failed execution result returned by coding or file runners.
type StepOutcome struct {
	Ref    string
	Result map[string]any
	Synced *memory.Source
}

// Deps supplies external database, settings, workflow planning, execution engine, and run-finalization collaborators.
type Deps struct {
	DB                      *pgxpool.Pool
	Client                  *http.Client
	Engine                  ExecutionEngine
	LoadSettings            func(ctx context.Context, owner string) (core.Settings, error)
	WorkflowConnection      func(ctx context.Context, owner, provider string) (core.Connection, error)
	LoadWorkflowPlan        func(ctx context.Context, tx pgx.Tx, owner, id string) (tools.WorkflowPlan, error)
	WorkflowEvidenceCurrent func(ctx context.Context, tx pgx.Tx, owner string, p tools.WorkflowPlan) (bool, error)
	WorkflowHash            func(p tools.WorkflowPlan) string
	PolicyAllowsStep        func(policy, tool string) bool
	ProviderRecoveryAllowed func(ctx context.Context, tx pgx.Tx, owner, id, tool string) (bool, error)
	ReserveRunRecovery      func(ctx context.Context, tx pgx.Tx, owner, id string) (bool, error)
	FinishRun               func(ctx context.Context, j core.Job, r tools.RunRecord, state string, result StepOutcome) error
	FinalizeRun             func(ctx context.Context, tx pgx.Tx, j core.Job, r tools.RunRecord, state string, result StepOutcome) error
}

// Service owns coding execution/routing, workflow execution/DAG advancement, file atomic execution, and computer-use policy gates.
type Service struct {
	deps Deps
}

// New constructs an execengine Service with the supplied dependencies.
func New(deps Deps) *Service {
	if deps.Engine == nil {
		deps.Engine = NewSpoolRunnerAdapter()
	}
	return &Service{deps: deps}
}

func (s *Service) engine() ExecutionEngine {
	if s.deps.Engine != nil {
		return s.deps.Engine
	}
	return NewSpoolRunnerAdapter()
}
