package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"embed"
	"encoding/hex"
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

	"continuum/internal/core"
	"continuum/internal/memory"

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

type homeRequestFlight struct {
	done chan struct{}
}

type homeFlightGate struct {
	mu      sync.Mutex
	flights map[string]*homeRequestFlight
}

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
