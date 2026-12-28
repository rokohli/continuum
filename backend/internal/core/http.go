package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ChecklistPromptInfo carries interactive checklist selection context for Home project reviews.
type ChecklistPromptInfo struct {
	Project string
	Paths   []string
}

// PreparedRecordResult is the canonical 201 receipt returned by workflow/run preparation.
type PreparedRecordResult struct {
	ID             string `json:"id"`
	Hash           string `json:"hash"`
	Version        int    `json:"version,omitempty"`
	State          string `json:"state"`
	AutoApproved   bool   `json:"autoApproved"`
	ApprovalPolicy string `json:"approvalPolicy"`
}

// ServiceError captures a structured domain failure mapped cleanly to HTTP or Home responses.
type ServiceError struct {
	Status    int
	Message   string
	Code      string
	Err       error
	Checklist *ChecklistPromptInfo
}

// SvcFail builds a client-facing ServiceError with status and message.
func SvcFail(status int, message string) *ServiceError {
	return &ServiceError{Status: status, Message: message}
}

// SvcCode builds a client-facing ServiceError with an explicit error code.
func SvcCode(status int, message, code string) *ServiceError {
	return &ServiceError{Status: status, Message: message, Code: code}
}

// SvcInternal wraps an unexpected internal error for 500 handling.
func SvcInternal(err error) *ServiceError {
	return &ServiceError{Status: 500, Err: err}
}

// WriteServiceError renders err onto w preserving exact status codes and JSON shape.
func WriteServiceError(w http.ResponseWriter, err *ServiceError) {
	if err == nil {
		return
	}
	if err.Status >= 500 {
		Internal(w, err.Err)
		return
	}
	if err.Code != "" {
		Encode(w, err.Status, map[string]string{"error": err.Message, "code": err.Code})
		return
	}
	Fail(w, err.Status, err.Message)
}

// Encode writes a JSON response with status code.
func Encode(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("response interrupted", "error", err)
	}
}

// Fail writes a standard JSON {"error": message} response.
func Fail(w http.ResponseWriter, status int, message string) {
	Encode(w, status, map[string]string{"error": message})
}

// Decode strictly decodes a single JSON request body up to 128 KiB, rejecting unknown fields.
func Decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || d.Decode(new(any)) != io.EOF {
		Fail(w, 400, "Invalid request body")
		return false
	}
	return true
}

// Internal logs a redacted 500 error and writes a generic JSON failure.
func Internal(w http.ResponseWriter, err error) {
	var dbErr interface{ SQLState() string }
	if errors.As(err, &dbErr) {
		slog.Error("database request failed", "sqlstate", dbErr.SQLState())
	} else {
		slog.Error("request failed", "type", fmt.Sprintf("%T", err))
	}
	Fail(w, 500, "Operation failed")
}

// QueryOffset parses the non-negative pagination offset query parameter.
func QueryOffset(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	return max(0, n)
}

// QueryJSON executes a single-row JSON query and writes 200 or 404/500.
func QueryJSON(ctx context.Context, db *pgxpool.Pool, w http.ResponseWriter, query string, args ...any) {
	var response json.RawMessage
	err := db.QueryRow(ctx, query, args...).Scan(&response)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && len(response) == 0) {
		Fail(w, 404, "Record not found")
		return
	}
	if err != nil {
		Internal(w, err)
		return
	}
	Encode(w, 200, response)
}

// ReadBounded reads at most n bytes from r, failing if the stream exceeds n bytes.
func ReadBounded(r io.Reader, n int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, n+1))
	if int64(len(b)) > n {
		return nil, errors.New("output exceeded limit")
	}
	return b, err
}
