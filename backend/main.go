package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"continuum/internal/actions"
	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/home"
	"continuum/internal/memory"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	buildRevision = "dev"
	buildTime     = ""
)

func (a *app) revision() string {
	if buildRevision != "" && buildRevision != "dev" {
		return buildRevision
	}
	if v := strings.TrimSpace(os.Getenv("CONTINUUM_REVISION")); v != "" {
		return v
	}
	if buildRevision != "" {
		return buildRevision
	}
	return "dev"
}

func (a *app) buildTimestamp() string {
	if buildTime != "" {
		return buildTime
	}
	return strings.TrimSpace(os.Getenv("CONTINUUM_BUILD_TIME"))
}

type homeRequestFlight = home.RequestFlight
type homeFlightGate = home.FlightGate

var embedStatusInitMu sync.Mutex

func (a *app) embedStatusStore() *memory.EmbedStatusCache {
	embedStatusInitMu.Lock()
	defer embedStatusInitMu.Unlock()
	if a.embedStatus == nil {
		a.embedStatus = &memory.EmbedStatusCache{Entries: map[memory.EmbedStatusKey]memory.EmbedStatusEntry{}}
	}
	return a.embedStatus
}

type app struct {
	db                *pgxpool.Pool
	key               cipher.AEAD
	origin, apiOrigin string
	client            *http.Client
	homeFlights       *homeFlightGate
	embedStatus       *memory.EmbedStatusCache
	memSvc            *memory.Service
	homeSvc           *home.Service
	actionsSvc        *actions.Service
	execSvc           *execengine.Service
}

func (a *app) actions() *actions.Service {
	if a.actionsSvc != nil {
		return a.actionsSvc
	}
	svc := actions.New(actions.Deps{
		DB:             a.db,
		Client:         a.client,
		Memory:         a.mem(),
		LoadSettings:   a.loadSettings,
		LoadConnection: a.loadConnection,
		AccessToken:    a.access,
		LocalChatModel: a.localChatModel,
		LocalModel:     a.localModel,
		ModelRequest:   a.modelRequest,
		HomeValidateStep: func(goal, tool string, p tools.Action) string {
			return home.HomeValidateStepAction(goal, tool, p, false, home.ProposalContext{})
		},
		SealCodingAction:          func(ctx context.Context, owner string, p *tools.Action, demo bool) (int, error) { return a.exec().SealCodingAction(ctx, owner, p, demo) },
		SealCodingApplyAction:     func(ctx context.Context, owner string, p *tools.Action, demo bool) (int, error) { return a.exec().SealCodingApplyAction(ctx, owner, p, demo) },
		CodingApprovalOverlaps:    execengine.CodingApprovalOverlaps,
		VerifyCodingArtifact:      execengine.VerifyCodingOutcomeArtifact,
		SealedCodingSnapshot:      execengine.SealedCodingSnapshot,
		SealedCodingApplySnapshot: execengine.SealedCodingApplySnapshot,
		CodingRecoveryAllowed:     codingRecoveryAllowed,
		ValidateCodingWorkflowDAG: execengine.ValidateCodingWorkflowDAG,
		HasWorkflowCycle:          execengine.HasWorkflowCycle,
		QueueWorkflowEntrySteps:   execengine.QueueWorkflowEntrySteps,
		AdvanceWorkflow:           execengine.AdvanceWorkflow,
		PropagateWorkflowStop:     execengine.PropagateWorkflowStop,
		RecordCodingRunHandoff:    func(ctx context.Context, tx pgx.Tx, r tools.RunRecord, result map[string]any) error { return a.exec().RecordCodingRunHandoff(ctx, tx, r, result) },
		RecordCodingApplyMemory:     execengine.RecordCodingApplyMemory,
		RedactComputerUseText:       execengine.RedactComputerUseText,
		ValidateBrowserSubmitProp:   a.validateBrowserSubmitProposal,
		ValidateBrowserSubmitApprov: a.validateBrowserSubmitApproval,
		ResumeBrowserTakeover:       a.resumeBrowserTakeover,
		ReconcileBrowserRun:         a.reconcileBrowserRun,
		BrowserSpoolConfigured:      func() bool { return codingSpool() != "" },
		ValidActionPath:           execengine.ValidActionPath,
		FileReadable:              execengine.FileReadable,
		FileWritable:              execengine.FileWritable,
		PrepareFileAction:         execengine.PrepareFileAction,
		ValidateApprovedFiles:     execengine.ValidateApprovedFiles,
		InspectActionFile:         execengine.InspectActionFile,
		RestoreFileProposal:       func(ctx context.Context, owner, id string, c core.Connection) (tools.Action, error) { return a.exec().RestoreFileProposal(ctx, owner, id, c) },
		ReadFileNote:              readFileNote,
		NoteFrontmatter:           noteFrontmatter,
		ProjectNoteFacts: func(body, project, mode string) []actions.FileFactAt {
			facts := projectNoteFacts(body, project, mode)
			out := make([]actions.FileFactAt, len(facts))
			for i, f := range facts {
				out[i] = actions.FileFactAt{Start: f.start, End: f.end, Fact: f.fact}
			}
			return out
		},
		SplitProjectNoteSections: func(body string, facts []actions.FileFactAt, size int) []string {
			converted := make([]projectFactAt, len(facts))
			for i, f := range facts {
				converted[i] = projectFactAt{start: f.Start, end: f.End, fact: f.Fact}
			}
			return splitProjectNoteSections(body, converted, size)
		},
		ExplicitImportProject:       explicitImportProject,
		ExplicitImportProjectStatus: explicitImportProjectStatus,
		LinkImportProject:           linkImportProject,
		RuleImportFacts:             ruleImportFacts,
		StoreImportFact:             storeImportFact,
		EnqueueEmbedJob:             enqueueConnectionEmbedJobTx,
	})
	return svc
}

func (a *app) exec() *execengine.Service {
	if a.execSvc != nil {
		return a.execSvc
	}
	return execengine.New(execengine.Deps{
		DB:                      a.db,
		Client:                  a.client,
		Engine:                  execengine.NewSpoolRunnerAdapter(),
		LoadSettings:            a.loadSettings,
		WorkflowConnection:      a.workflowConnection,
		LoadWorkflowPlan:        a.loadWorkflowPlan,
		WorkflowEvidenceCurrent: actions.WorkflowEvidenceCurrent,
		WorkflowHash:            actions.WorkflowHash,
		PolicyAllowsStep:        actions.PolicyAllowsStep,
		ProviderRecoveryAllowed: a.providerRecoveryAllowed,
		ReserveRunRecovery:      actions.ReserveRunRecovery,
		FinishRun: func(ctx context.Context, j core.Job, r tools.RunRecord, state string, result execengine.StepOutcome) error {
			return a.actions().FinishRun(ctx, j, r, state, actions.FromExecOutcome(result))
		},
		FinalizeRun: func(ctx context.Context, tx pgx.Tx, j core.Job, r tools.RunRecord, state string, result execengine.StepOutcome) error {
			return a.actions().FinalizeRun(ctx, tx, j, r, state, actions.FromExecOutcome(result))
		},
	})
}

func (a *app) home() *home.Service {
	if a.homeSvc != nil {
		return a.homeSvc
	}
	return home.New(home.Deps{
		DB:                        a.db,
		Client:                    a.client,
		Memory:                    a.mem(),
		Flights:                   a.homeGate(),
		Seal:                      a.seal,
		Unseal:                    a.unseal,
		LoadSettings:              a.loadSettings,
		WorkflowConnection:        a.workflowConnection,
		AccessToken:               a.access,
		ProviderRequest:           a.providerRequest,
		ReadApprovedDocument:      a.readApprovedDocument,
		FileWritable:              fileWritable,
		LoadComputerUsePolicy:     func(ctx context.Context, owner string) (core.ComputerUsePolicy, error) { return a.loadComputerUsePolicyTx(ctx, a.db, owner) },
		EvaluateComputerUseGate:   a.evaluateComputerUseGate,
		CodingOwner:               codingOwner,
		CodingSpool:               codingSpool,
		CodingRepos:               codingRepos,
		LoadCodingRegistry:        loadCodingRegistry,
		LoadWorkflowPlan:          a.loadWorkflowPlan,
		WorkflowEvidenceCurrent:   workflowEvidenceCurrent,
		PrepareWorkflow:           a.PrepareWorkflow,
		GetWorkflow:               a.GetWorkflow,
		PlanRun:                   a.PlanRun,
		GetRun:                    a.GetRun,
		LocalChatModel:            a.localChatModel,
		LocalModel:                a.localModel,
		LocalInstalledChatModels: func(ctx context.Context) ([]string, error) {
			installed, err := a.localInstalledChatModels(ctx)
			if err != nil {
				return nil, err
			}
			names := make([]string, 0, len(installed))
			for _, m := range installed {
				names = append(names, m.Name)
			}
			return names, nil
		},
		ReviewModelDisclosure:     a.reviewModelDisclosure,
		ReserveModelCall:          a.reserveModelCall,
		SendModelDisclosure:       a.sendModelDisclosure,
		RecordModelCall:           a.recordModelCall,
		RecordModelCallDetailed:   a.recordModelCallDetailed,
		RequestModel:              requestModel,
		LoadMonitoringPreferences: a.loadMonitoringPreferences,
		ChooseChecklistPath:       chooseChecklistPath,
	})
}

func (a *app) loadMonitoringPreferences(ctx context.Context, owner string) map[string]any {
	monitorCfg := defaultProactive()
	var monitorRaw []byte
	if a.db != nil {
		if mErr := a.db.QueryRow(ctx, `SELECT config FROM proactive_monitor WHERE owner=$1`, owner).Scan(&monitorRaw); mErr == nil {
			_ = json.Unmarshal(monitorRaw, &monitorCfg)
		}
	}
	return map[string]any{
		"enabled":    monitorCfg.Enabled,
		"mode":       monitorCfg.Mode,
		"sources":    monitorCfg.Sources,
		"quietStart": monitorCfg.QuietStart,
		"quietEnd":   monitorCfg.QuietEnd,
	}
}

func (a *app) mem() *memory.Service {
	if a.memSvc != nil {
		return a.memSvc
	}
	return memory.New(memory.Deps{
		DB: a.db,
		LoadSettings: func(ctx context.Context, owner string) (memory.SettingsView, error) {
			p, err := a.loadSettings(ctx, owner)
			if err != nil {
				return memory.SettingsView{}, err
			}
			return memory.SettingsView{
				Timezone:       p.Timezone,
				Inference:      p.Inference,
				Model:          p.Model,
				EmbeddingModel: p.EmbeddingModel,
				DailyCents:     p.DailyCents,
			}, nil
		},
		LoadConnection: func(ctx context.Context, owner, id string) (memory.ConnectionView, error) {
			c, err := a.loadConnection(ctx, owner, id)
			if err != nil {
				return memory.ConnectionView{}, err
			}
			return memory.ConnectionView{
				Provider: c.Provider,
				Status:   c.Status,
				HostSync: c.Config.HostSync,
			}, nil
		},
		LocalModelIdentity:        a.localModelIdentity,
		LocalModelIdentityWithDim: a.localModelIdentityWithDim,
		Embedding:                 a.embedding,
		Embeddings:                a.embeddings,
		EmbedStatus:               a.embedStatusStore(),
		Answer: func(ctx context.Context, owner string, cfg memory.SettingsView, question, status string, registry []memory.AnswerEvidence, metrics *memory.ModelAnswerMetrics, consent string, review **core.MemoryDisclosure) ([][]memory.AnswerEvidence, error) {
			return a.answer(ctx, owner, settings{
				Timezone:       cfg.Timezone,
				Inference:      cfg.Inference,
				Model:          cfg.Model,
				EmbeddingModel: cfg.EmbeddingModel,
				DailyCents:     cfg.DailyCents,
			}, question, status, registry, metrics, consent, review)
		},
		QuickAssistant: func(ctx context.Context, owner, question, timezone string, started time.Time) (any, bool, error) {
			reply, handled, err := a.assistantContext(ctx, owner, question, timezone, started)
			if err != nil || !handled {
				return nil, handled, err
			}
			return &reply, true, nil
		},
		IngestFiles: ingestFileFacts,
	})
}

func env(key, fallback string) string { return core.Env(key, fallback) }

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("startup", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer db.Close()
	if err := migrate(ctx, db); err != nil {
		return fmt.Errorf("migration: %w", err)
	}
	key, err := hex.DecodeString(os.Getenv("CONTINUUM_KEY"))
	if err != nil || len(key) != 32 {
		return errors.New("CONTINUUM_KEY must be 64 hex characters")
	}
	block, _ := aes.NewCipher(key)
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	a := &app{db: db, key: aead, origin: env("WEB_ORIGIN", "http://localhost:3000"), apiOrigin: env("API_ORIGIN", "http://localhost:8080"), client: &http.Client{Timeout: 18 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		a.worker(ctx)
		return nil
	}
	srv := &http.Server{Addr: env("LISTEN_ADDR", "127.0.0.1:8080"), Handler: a.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(drain)
	}()
	slog.Info("api listening", "address", srv.Addr)
	err = srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func migrate(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(731127); CREATE TABLE IF NOT EXISTS schema_migrations(version text PRIMARY KEY)`); err != nil {
		return err
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		tag, err := tx.Exec(ctx, "INSERT INTO schema_migrations VALUES($1) ON CONFLICT DO NOTHING", entry.Name())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		sql, err := migrations.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, string(sql)); err != nil {
			return err
		}
		if entry.Name() == "020.sql" {
			if err = reconcileActivity(ctx, tx); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func randomToken() string { return core.RandomToken() }
func randBytes(n int) []byte { return core.RandBytes(n) }
func digest(b []byte) string { return core.Digest(b) }
func (a *app) seal(value []byte, binding string) []byte {
	return core.Seal(a.key, value, binding)
}
func (a *app) unseal(value []byte, binding string) ([]byte, error) {
	return core.Unseal(a.key, value, binding)
}
func encode(w http.ResponseWriter, status int, v any) { core.Encode(w, status, v) }
func fail(w http.ResponseWriter, status int, message string) {
	core.Fail(w, status, message)
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return core.Decode(w, r, v)
}
func (a *app) query(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	core.QueryJSON(r.Context(), a.db, w, query, args...)
}
func internal(w http.ResponseWriter, err error) { core.Internal(w, err) }
func uid(r *http.Request) string               { return r.Context().Value(ownerContext{}).(string) }
func sqlID(r *http.Request) string             { return strings.ToLower(r.PathValue("id")) }

type ownerContext struct{}

type checklistPromptInfo = core.ChecklistPromptInfo
type preparedRecordResult = core.PreparedRecordResult
type serviceError = core.ServiceError

func svcFail(status int, message string) *serviceError { return core.SvcFail(status, message) }
func svcCode(status int, message, code string) *serviceError {
	return core.SvcCode(status, message, code)
}
func svcInternal(err error) *serviceError                     { return core.SvcInternal(err) }
func writeServiceError(w http.ResponseWriter, err *serviceError) {
	core.WriteServiceError(w, err)
}
