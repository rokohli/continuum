package execengine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/tools"
)

// EngineCapabilities describes an execution engine's live availability, allowlisted repos, and providers.
type EngineCapabilities struct {
	Enabled      bool                        `json:"enabled"`
	Available    bool                        `json:"available"`
	UpdatedAt    *time.Time                  `json:"updatedAt"`
	Repositories []string                    `json:"repositories"`
	Providers    []core.CodingRunnerProvider `json:"providers"`
	CodexCLI     bool                        `json:"codexCli"`
	ClaudeCLI    bool                        `json:"claudeCli"`
}

// DispatchRequest holds a prepared execution request envelope for an ExecutionEngine.
type DispatchRequest struct {
	RunID    string
	Kind     string // "run" or "apply"
	Path     string // optional engine-specific target locator override (used by spool callers)
	Envelope map[string]any
}

// ExecutionEngine defines the pluggable boundary between Continuum's durable
// workflow/approval state machine and a coding execution backend (P3-09 / P3-10).
//
// Implementations own job transport, milestone event streams, cancellation signals,
// and receipt/artifact retrieval. Continuum retains Postgres state transitions,
// owner locking, overlap checks, cryptographic approval seals, and memory writeback.
type ExecutionEngine interface {
	// Name returns a short stable identifier for the engine (e.g. "spool").
	Name() string
	// Configured reports whether the engine has its required runtime configuration (e.g. CODING_SPOOL).
	Configured() bool
	// OwnerAllowed reports whether owner is permitted to submit jobs to this engine.
	OwnerAllowed(owner string) bool
	// Repositories returns the sorted allowlist of configured repositories.
	Repositories() []string
	// AllowedRepo reports whether repo is permitted by this engine's allowlist.
	AllowedRepo(repo string) bool
	// LoadRegistry returns the fresh provider/repository status registry.
	LoadRegistry() core.CodingRegistry
	// Capabilities returns live engine status for /api/coding/info.
	Capabilities(owner string) EngineCapabilities
	// DispatchTarget returns the engine's canonical dispatch locator for runID (e.g. request.json path).
	DispatchTarget(runID string) string
	// HasDispatch reports whether a request for target has already been dispatched.
	HasDispatch(target string) (bool, error)
	// Dispatch publishes an approved execution request envelope idempotently.
	Dispatch(ctx context.Context, req DispatchRequest) error
	// HasReceipt reports whether a final receipt exists for runID.
	HasReceipt(runID string) (bool, error)
	// ReadEvents returns normalized provider events starting at offset.
	ReadEvents(ctx context.Context, runID string, offset int) ([]CodingEvent, error)
	// Cancel signals the engine to stop runID. Must be idempotent.
	Cancel(ctx context.Context, runID string) error
	// ReadReceipt reads and validates the final receipt for r, returning os.ErrNotExist if pending.
	ReadReceipt(ctx context.Context, r tools.RunRecord) (StepOutcome, string, error)
	// VerifyArtifact validates a coding outcome's patch artifact digest, byte size, and base snapshot.
	VerifyArtifact(runID, repo, expectedBase string, result map[string]any) (core.CodingArtifact, string, error)
}

// SpoolRunnerAdapter implements ExecutionEngine using the existing filesystem spool
// protocol (CODING_SPOOL, registry JSON, request.json / events.ndjson / result.json,
// host.mjs / cli.mjs).
type SpoolRunnerAdapter struct{}

// NewSpoolRunnerAdapter constructs the default filesystem spool ExecutionEngine.
func NewSpoolRunnerAdapter() *SpoolRunnerAdapter { return &SpoolRunnerAdapter{} }

var _ ExecutionEngine = (*SpoolRunnerAdapter)(nil)

func (*SpoolRunnerAdapter) Name() string                      { return "spool" }
func (*SpoolRunnerAdapter) Configured() bool                  { return CodingSpool() != "" }
func (*SpoolRunnerAdapter) OwnerAllowed(owner string) bool    { return CodingOwner(owner) }
func (*SpoolRunnerAdapter) Repositories() []string            { return CodingRepos() }
func (*SpoolRunnerAdapter) AllowedRepo(repo string) bool      { return AllowedCodingRepo(repo) }
func (*SpoolRunnerAdapter) LoadRegistry() core.CodingRegistry { return LoadCodingRegistry() }

func (*SpoolRunnerAdapter) Capabilities(owner string) EngineCapabilities {
	_, codex := exec.LookPath("codex")
	_, claude := exec.LookPath("claude")
	caps := EngineCapabilities{
		Enabled:      CodingOwner(owner) && CodingSpool() != "",
		Repositories: []string{},
		Providers:    []core.CodingRunnerProvider{},
		CodexCLI:     codex == nil,
		ClaudeCLI:    claude == nil,
	}
	if caps.Enabled {
		caps.Repositories = CodingRepos()
		registry := LoadCodingRegistry()
		caps.Available = !registry.UpdatedAt.IsZero()
		if caps.Available {
			ts := registry.UpdatedAt
			caps.UpdatedAt = &ts
		}
		caps.Providers = append(caps.Providers, registry.Providers...)
	}
	return caps
}

func (*SpoolRunnerAdapter) DispatchTarget(runID string) string {
	return filepath.Join(CodingSpool(), runID, "request.json")
}

func (*SpoolRunnerAdapter) HasDispatch(target string) (bool, error) {
	_, err := os.Stat(target)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (a *SpoolRunnerAdapter) Dispatch(_ context.Context, req DispatchRequest) error {
	target := req.Path
	if target == "" {
		target = a.DispatchTarget(req.RunID)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	envelope := req.Envelope
	if envelope == nil {
		envelope = map[string]any{}
	}
	if art, ok := envelope["artifact"].(map[string]any); envelope["artifact"] == nil || (ok && art == nil) {
		delete(envelope, "artifact")
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	return AtomicFile(target, payload)
}

func (*SpoolRunnerAdapter) HasReceipt(runID string) (bool, error) {
	spool := CodingSpool()
	if spool == "" {
		return false, nil
	}
	_, err := os.Stat(filepath.Join(spool, runID, "result.json"))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (*SpoolRunnerAdapter) ReadEvents(_ context.Context, runID string, offset int) ([]CodingEvent, error) {
	f, err := os.Open(filepath.Join(CodingSpool(), runID, "events.ndjson"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	log, readErr := core.ReadBounded(f, 1<<20)
	_ = f.Close()
	if readErr != nil {
		return nil, readErr
	}
	lines := strings.Split(string(log), "\n")
	start := min(offset, len(lines)-1)
	if start < 0 {
		start = 0
	}
	out := make([]CodingEvent, 0, len(lines)-1-start)
	for _, line := range lines[start : len(lines)-1] {
		event, parseErr := NormalizeCodingEvent(line)
		if parseErr != nil {
			return nil, parseErr
		}
		out = append(out, event)
	}
	return out, nil
}

func (*SpoolRunnerAdapter) Cancel(_ context.Context, runID string) error {
	dir := filepath.Join(CodingSpool(), runID)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return AtomicFile(filepath.Join(dir, "cancel"), nil)
}

func (*SpoolRunnerAdapter) ReadReceipt(_ context.Context, r tools.RunRecord) (StepOutcome, string, error) {
	dir := filepath.Join(CodingSpool(), r.ID)
	if r.Tool == "coding.apply" {
		return ReadCodingApplyReceipt(dir, r)
	}
	return ReadCodingReceipt(dir, r)
}

func (*SpoolRunnerAdapter) VerifyArtifact(runID, repo, expectedBase string, result map[string]any) (core.CodingArtifact, string, error) {
	return VerifyCodingOutcomeArtifact(runID, repo, expectedBase, result)
}
