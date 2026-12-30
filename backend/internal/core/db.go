package core

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrRemoteModelBlocked    = errors.New("Remote or cloud-proxied model blocked for private local inference")
	ErrModelMissing          = errors.New("Local Ollama model is not installed")
	ErrOllamaEndpointBlocked = errors.New("Configure Ollama at a local endpoint")
)

// UUIDRE matches canonical 36-character UUID strings.
var UUIDRE = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// RepoRE matches owner/repository GitHub slugs.
var RepoRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ActiveRelationship is the canonical SQL predicate filtering out excluded entity links.
const ActiveRelationship = `x.relationship<>'excluded' AND (x.relationship='confirmed' OR NOT EXISTS(
 SELECT 1 FROM source_entities excluded WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity)
 AND excluded.relationship='excluded'))`

// UnqualifiedMailSuggestion identifies passive non-actionable Gmail suggestions excluded from open loops.
const UnqualifiedMailSuggestion = `(origin='gmail' AND status='suggested' AND NOT mail_actionable)`

// FilesOwner reports whether owner matches the configured local-files mount owner UUID.
func FilesOwner(owner string) bool {
	allowed := os.Getenv("CONTINUUM_FILES_OWNER")
	return UUIDRE.MatchString(allowed) && strings.EqualFold(owner, allowed)
}

// AuditSecurityFailure writes a sanitized security audit entry if db and owner are valid.
func AuditSecurityFailure(ctx context.Context, db *pgxpool.Pool, owner, event string) {
	if db == nil || !UUIDRE.MatchString(owner) {
		return
	}
	clean := Truncate(strings.TrimSpace(SanitizeUntrustedText(event, false)), 240)
	if clean == "" {
		return
	}
	_, _ = db.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, clean)
}

// Env returns the named environment variable if non-empty, otherwise fallback.
func Env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// LockOwner acquires a row-level FOR UPDATE lock on the owner's user row.
func LockOwner(ctx context.Context, tx pgx.Tx, owner string) error {
	var id string
	return tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", owner).Scan(&id)
}

// Truncate normalizes invalid UTF-8, strips null bytes, and caps at n runes.
func Truncate(s string, n int) string {
	clean := strings.ReplaceAll(strings.ToValidUTF8(s, "\ufffd"), "\x00", "")
	r := []rune(clean)
	if len(r) > n {
		return string(r[:n])
	}
	return clean
}

// ValidRepo reports whether name is a valid owner/name repository slug.
func ValidRepo(name string) bool {
	if len(name) > 220 || !RepoRE.MatchString(name) {
		return false
	}
	for _, p := range strings.Split(name, "/") {
		if p == "." || p == ".." {
			return false
		}
	}
	return true
}

// ValidTaskStatus reports whether s is a supported task status.
func ValidTaskStatus(s string) bool {
	switch s {
	case "suggested", "open", "waiting", "in_progress", "awaiting_review", "blocked", "completed", "dismissed":
		return true
	}
	return false
}

// IsCodingProvider reports whether name is one of the concrete coding runner providers.
func IsCodingProvider(name string) bool {
	return name == "codex" || name == "claude" || name == "grok" || name == "antigravity"
}

// IsComputerUseTool identifies browser, desktop, and computer-use tools so
// existing ask/local/full tiers never implicitly authorize them.
func IsComputerUseTool(tool string) bool {
	lower := strings.ToLower(strings.TrimSpace(tool))
	return strings.HasPrefix(lower, "browser.") ||
		strings.HasPrefix(lower, "desktop.") ||
		strings.HasPrefix(lower, "computer.")
}

var (
	browserTools              = []string{"browser.inspect", "browser.submit"}
	spoolBackedTools          = []string{"coding.run", "coding.apply", "browser.inspect", "browser.submit"}
	awaitsReceiptOnCancelList = []string{"coding.run", "coding.apply", "browser.submit"}
)

// IsBrowserTool reports whether tool is one of the implemented loopback browser tools.
func IsBrowserTool(tool string) bool {
	return tool == "browser.inspect" || tool == "browser.submit"
}

// BrowserTools returns a fresh slice of implemented loopback browser tool names for SQL ANY($n) predicates.
func BrowserTools() []string {
	out := make([]string, len(browserTools))
	copy(out, browserTools)
	return out
}

// IsSpoolBackedTool reports whether tool executes through the isolated runner spool
// and retains uncertain receipts across the recovery window.
func IsSpoolBackedTool(tool string) bool {
	for _, candidate := range spoolBackedTools {
		if tool == candidate {
			return true
		}
	}
	return false
}

// SpoolBackedTools returns a fresh slice of spool-backed tool names for SQL ANY($n) predicates.
func SpoolBackedTools() []string {
	out := make([]string, len(spoolBackedTools))
	copy(out, spoolBackedTools)
	return out
}

// AwaitsReceiptOnCancel reports whether executing runs of tool keep their job lease
// and empty outcome after cancellation so the worker can settle the final receipt or uncertainty.
func AwaitsReceiptOnCancel(tool string) bool {
	for _, candidate := range awaitsReceiptOnCancelList {
		if tool == candidate {
			return true
		}
	}
	return false
}

// AwaitsReceiptOnCancelTools returns a fresh slice of tools that await runner receipts on cancel for SQL ANY($n) predicates.
func AwaitsReceiptOnCancelTools() []string {
	out := make([]string, len(awaitsReceiptOnCancelList))
	copy(out, awaitsReceiptOnCancelList)
	return out
}

// WeekdayHours defines a daily HH:MM–HH:MM scheduling window.
type WeekdayHours struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// MemoryDisclosure carries an approval-gated hosted inference payload and sealed consent token.
type MemoryDisclosure struct {
	Endpoint string `json:"endpoint"`
	Payload  string `json:"payload"`
	Token    string `json:"token"`
	Expires  int64  `json:"-"`
	Purpose  string `json:"-"`
}

// Clocks parses and validates the Start and End HH:MM bounds.
func (p *WeekdayHours) Clocks() (time.Time, time.Time, bool) {
	if p == nil {
		p = &WeekdayHours{Start: "09:00", End: "17:00"}
	}
	const layout = "15:04"
	start, startErr := time.Parse(layout, p.Start)
	end, endErr := time.Parse(layout, p.End)
	return start, end, startErr == nil && endErr == nil && start.Format(layout) == p.Start && end.Format(layout) == p.End && start.Before(end)
}

// AutoExternalDailyLimit caps automatic external actions per owner in a rolling 24-hour window.
const AutoExternalDailyLimit = 25

// ReserveAutomaticExternalActions atomically checks and reserves requested automatic external actions.
// The caller must hold LockOwner and commit the reservation together with the queue entry.
func ReserveAutomaticExternalActions(ctx context.Context, tx pgx.Tx, owner string, requested int) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO automatic_external_reservations(owner,actions)
 SELECT $1,$2::integer WHERE $2::integer + (SELECT coalesce(sum(actions),0) FROM automatic_external_reservations
 WHERE owner=$1 AND reserved_at>now()-interval '24 hours') <= $3`, owner, requested, AutoExternalDailyLimit)
	return tag.RowsAffected() == 1, err
}

// CurrentApprovalPolicy loads the owner's configured approvalPolicy ("ask", "local", or "full").
func CurrentApprovalPolicy(ctx context.Context, tx pgx.Tx, owner string) (policy string, err error) {
	err = tx.QueryRow(ctx, `SELECT coalesce(settings->>'approvalPolicy','ask') FROM users WHERE id=$1`, owner).Scan(&policy)
	return policy, err
}

// RecordRunEvent appends a structured stage event for a run inside tx.
func RecordRunEvent(ctx context.Context, tx pgx.Tx, owner, id, stage string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data) VALUES($1,$2,$3,$4)`, owner, id, stage, raw)
	return err
}

// ValidFileFolders validates local file folder selections for disjointness and path safety.
func ValidFileFolders(folders []string) bool {
	if len(folders) == 0 || len(folders) > 32 {
		return false
	}
	for i, folder := range folders {
		if !fs.ValidPath(folder) || len(folder) > 512 || strings.ContainsAny(folder, "\\\x00\r\n") {
			return false
		}
		if folder != "." {
			for _, part := range strings.Split(folder, "/") {
				if strings.HasPrefix(part, ".") {
					return false
				}
			}
		}
		for _, other := range folders[:i] {
			if folder == other || folder == "." || other == "." || strings.HasPrefix(folder, other+"/") || strings.HasPrefix(other, folder+"/") {
				return false
			}
		}
	}
	return true
}
