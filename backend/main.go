package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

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

type homeRequestFlight struct {
	done chan struct{}
}

type homeFlightGate struct {
	mu      sync.Mutex
	flights map[string]*homeRequestFlight
}

type app struct {
	db                *pgxpool.Pool
	key               cipher.AEAD
	origin, apiOrigin string
	client            *http.Client
	homeFlights       *homeFlightGate
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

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

func randomToken() string { return base64.RawURLEncoding.EncodeToString(randBytes(32)) }
func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (a *app) seal(value []byte, binding string) []byte {
	nonce := randBytes(a.key.NonceSize())
	return a.key.Seal(nonce, nonce, value, []byte(binding))
}
func (a *app) unseal(value []byte, binding string) ([]byte, error) {
	n := a.key.NonceSize()
	if len(value) < n {
		return nil, errors.New("missing credential")
	}
	return a.key.Open(nil, value[:n], value[n:], []byte(binding))
}
func encode(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("response interrupted", "error", err)
	}
}
func fail(w http.ResponseWriter, status int, message string) {
	encode(w, status, map[string]string{"error": message})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "Invalid request body")
		return false
	}
	return true
}
func (a *app) query(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	var response json.RawMessage
	err := a.db.QueryRow(r.Context(), query, args...).Scan(&response)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(response) == 0) {
		fail(w, 404, "Record not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, response)
}
func internal(w http.ResponseWriter, err error) {
	var dbErr interface{ SQLState() string }
	if errors.As(err, &dbErr) {
		slog.Error("database request failed", "sqlstate", dbErr.SQLState())
	} else {
		slog.Error("request failed", "type", fmt.Sprintf("%T", err))
	}
	fail(w, 500, "Operation failed")
}
func uid(r *http.Request) string   { return r.Context().Value(ownerContext{}).(string) }
func sqlID(r *http.Request) string { return strings.ToLower(r.PathValue("id")) }

type ownerContext struct{}

type checklistPromptInfo struct {
	Project string
	Paths   []string
}

type preparedRecordResult struct {
	ID             string `json:"id"`
	Hash           string `json:"hash"`
	Version        int    `json:"version,omitempty"`
	State          string `json:"state"`
	AutoApproved   bool   `json:"autoApproved"`
	ApprovalPolicy string `json:"approvalPolicy"`
}

type serviceError struct {
	Status    int
	Message   string
	Code      string
	Err       error
	Checklist *checklistPromptInfo
}

func svcFail(status int, message string) *serviceError {
	return &serviceError{Status: status, Message: message}
}

func svcCode(status int, message, code string) *serviceError {
	return &serviceError{Status: status, Message: message, Code: code}
}

func svcInternal(err error) *serviceError {
	return &serviceError{Status: 500, Err: err}
}

func writeServiceError(w http.ResponseWriter, err *serviceError) {
	if err == nil {
		return
	}
	if err.Status >= 500 {
		internal(w, err.Err)
		return
	}
	if err.Code != "" {
		encode(w, err.Status, map[string]string{"error": err.Message, "code": err.Code})
		return
	}
	fail(w, err.Status, err.Message)
}
