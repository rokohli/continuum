package core

import (
	"errors"
	"strings"
	"time"
)

// ContainsFold reports whether any element of values matches v under Unicode case-folding.
func ContainsFold(values []string, v string) bool {
	for _, entry := range values {
		if strings.EqualFold(entry, v) {
			return true
		}
	}
	return false
}

// Settings holds persisted per-owner workspace, model, and approval preferences.
type Settings struct {
	Timezone            string        `json:"timezone"`
	Inference           string        `json:"inference"`
	Model               string        `json:"model"`
	EmbeddingModel      string        `json:"embeddingModel"`
	RetentionDays       int           `json:"retentionDays"`
	SyncMinutes         int           `json:"syncMinutes"`
	DailyCents          int           `json:"dailyCents"`
	DailyTokens         int           `json:"dailyTokens,omitempty"`
	MaxConcurrentCoding int           `json:"maxConcurrentCoding,omitempty"`
	CodingProvider      string        `json:"codingProvider"`
	CodingMinutes       int           `json:"codingMinutes"`
	ApprovalPolicy      string        `json:"approvalPolicy"`
	WeekdayHours        *WeekdayHours `json:"weekdayHours,omitempty"`
}

// DefaultSettings returns the canonical baseline user settings.
func DefaultSettings() Settings {
	return Settings{
		Timezone:       "America/Los_Angeles",
		Inference:      "ollama",
		RetentionDays:  365,
		SyncMinutes:    20,
		DailyCents:     100,
		CodingProvider: "codex",
		CodingMinutes:  10,
		ApprovalPolicy: "ask",
	}
}

// ConnectionConfig stores provider-specific sync selections and local file write grants.
type ConnectionConfig struct {
	Selected     []string        `json:"selected"`
	Exclude      []string        `json:"exclude"`
	HistoryDays  int             `json:"historyDays"`
	WriteFolders map[string]bool `json:"writeFolders,omitempty"`
	WriteGrant   string          `json:"writeGrant,omitempty"`
	HostSync     bool            `json:"hostSync,omitempty"`
}

// Connection represents a configured external or local source connection.
type Connection struct {
	ID, Owner, Provider, Account, Status, Scopes string
	Credential                                   []byte
	Config                                       ConnectionConfig
	Cursor                                       map[string]string
}

// TaskInput captures task creation and update payloads.
type TaskInput struct {
	Title, Description, Project, Kind, Status string
	Priority                                  int
	DueAt                                     *time.Time
}

// Job identifies a leased background worker task.
type Job struct {
	ID, Owner, Kind, Target, Lease string
	Attempt                        int
	Generation                     int64
}

// CodingProviderStatus summarizes eligibility and historical telemetry for coding provider routing.
type CodingProviderStatus struct {
	Agent          string   `json:"agent"`
	Ready          bool     `json:"ready"`
	Intents        []string `json:"intents"`
	Reliability    *float64 `json:"reliability"`
	CostCents      *float64 `json:"costCents"`
	TotalTokens    *int64   `json:"totalTokens"`
	LatencyMS      *int64   `json:"latencyMs"`
	QuotaRemaining *int64   `json:"quotaRemaining"`
}

// CodingRunnerProvider describes an installed provider advertised in the runner registry.
type CodingRunnerProvider struct {
	Agent          string   `json:"agent"`
	Model          string   `json:"model"`
	WireModel      string   `json:"wireModel,omitempty"`
	Intents        []string `json:"intents"`
	Experimental   bool     `json:"experimental,omitempty"`
	QuotaRemaining *int64   `json:"quotaRemaining"`
}

// BrowserRunnerHost advertises one isolated Playwright Chromium runtime verified by a live launch.
type BrowserRunnerHost struct {
	ProfileID    string `json:"profileId"`
	Fingerprint  string `json:"fingerprint"`
	Runtime      string `json:"runtime"`
	LoopbackOnly bool   `json:"loopbackOnly"`
}

// BrowserRunnerStatus reports verified browser inspection readiness in status.json.
type BrowserRunnerStatus struct {
	Available    bool                `json:"available"`
	Runtime      string              `json:"runtime,omitempty"`
	LoopbackOnly bool                `json:"loopbackOnly,omitempty"`
	Error        string              `json:"error,omitempty"`
	Hosts        []BrowserRunnerHost `json:"hosts,omitempty"`
}

// CodingRegistry represents the runner host status file read from CODING_REGISTRY.
type CodingRegistry struct {
	UpdatedAt    time.Time              `json:"updatedAt"`
	Repositories map[string]string      `json:"repositories"`
	Providers    []CodingRunnerProvider `json:"providers"`
	Browser      BrowserRunnerStatus    `json:"browser,omitempty"`
}

// CodingArtifact represents a verified patch artifact manifest produced by coding.run.
type CodingArtifact struct {
	Kind          string   `json:"kind"`
	RunID         string   `json:"runId,omitempty"`
	Repository    string   `json:"repository,omitempty"`
	Base          string   `json:"base,omitempty"`
	Status        string   `json:"status"`
	Digest        string   `json:"digest,omitempty"`
	Bytes         int      `json:"bytes"`
	Files         []string `json:"files,omitempty"`
	OmittedReason string   `json:"omittedReason,omitempty"`
}

// ComputerUsePolicy captures fail-closed browser and desktop automation controls for an owner.
type ComputerUsePolicy struct {
	BrowserEnabled   bool       `json:"browserEnabled"`
	DesktopEnabled   bool       `json:"desktopEnabled"`
	AllowWrites      bool       `json:"allowWrites"`
	AllowDownloads   bool       `json:"allowDownloads"`
	AllowUploads     bool       `json:"allowUploads"`
	IsolatedProfile  bool       `json:"isolatedProfile"`
	CredentialMode   string     `json:"credentialMode"`
	AllowedOrigins   []string   `json:"allowedOrigins"`
	AllowedApps      []string   `json:"allowedApps"`
	MaxDownloadBytes int        `json:"maxDownloadBytes"`
	EmergencyStop    bool       `json:"emergencyStop"`
	StoppedAt        *time.Time `json:"stoppedAt,omitempty"`
	StopReason       string     `json:"stopReason,omitempty"`
	PolicyVersion    int        `json:"policyVersion"`
	UpdatedAt        *time.Time `json:"updatedAt,omitempty"`
	PairedHosts      int                 `json:"pairedHosts"`
	RuntimeAvailable bool                `json:"runtimeAvailable"`
	RuntimeHosts     []BrowserRunnerHost `json:"runtimeHosts,omitempty"`
	RuntimeError     string              `json:"runtimeError,omitempty"`
}

// ComputerUseHost describes a paired browser/desktop execution host.
type ComputerUseHost struct {
	ID             string     `json:"id"`
	Label          string     `json:"label"`
	Fingerprint    string     `json:"fingerprint"`
	BrowserAllowed bool       `json:"browserAllowed"`
	DesktopAllowed bool       `json:"desktopAllowed"`
	ProfileID      string     `json:"profileId"`
	Status         string     `json:"status"`
	PairedAt       time.Time  `json:"pairedAt"`
	RevokedAt      *time.Time `json:"revokedAt,omitempty"`
}

// ComputerUseActionRequest is the evaluation payload for the fail-closed computer-use gate.
type ComputerUseActionRequest struct {
	Tool                string            `json:"tool"`
	Mode                string            `json:"mode"`
	ActionKind          string            `json:"actionKind"`
	Operation           string            `json:"operation"`
	Destination         string            `json:"destination"`
	Target              string            `json:"target,omitempty"`
	Payload             map[string]string `json:"payload,omitempty"`
	HostID              string            `json:"hostId"`
	ProfileID           string            `json:"profileId,omitempty"`
	ObservationRunID    string            `json:"observationRunId,omitempty"`
	DOMHash             string            `json:"domHash,omitempty"`
	UploadPath          string            `json:"uploadPath,omitempty"`
	DownloadName        string            `json:"downloadName,omitempty"`
	DownloadBytes       int64             `json:"downloadBytes,omitempty"`
	UntrustedSource     bool              `json:"untrustedSource,omitempty"`
	UserAuthorized      *bool             `json:"userAuthorized,omitempty"`
	RequiresTakeover    bool              `json:"requiresTakeover,omitempty"`
	ApprovalHash        string            `json:"approvalHash,omitempty"`
	SealedPolicyVersion int               `json:"sealedPolicyVersion,omitempty"`
	PolicyTier          string            `json:"policyTier,omitempty"`
}

// ComputerUseGateResult returns the gate decision and sealed approval hash.
type ComputerUseGateResult struct {
	Allowed         bool   `json:"allowed"`
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
	Mode            string `json:"mode,omitempty"`
	ActionKind      string `json:"actionKind,omitempty"`
	Destination     string `json:"destination,omitempty"`
	HostID          string `json:"hostId,omitempty"`
	ProfileID       string `json:"profileId,omitempty"`
	ApprovalHash    string `json:"approvalHash,omitempty"`
	PolicyVersion   int    `json:"policyVersion"`
	ManualRequired  bool   `json:"manualRequired"`
	AutoApproved    bool   `json:"autoApproved"`
	IsolatedProfile bool   `json:"isolatedProfile"`
	CredentialMode  string `json:"credentialMode"`
}

// ReviewSource identifies a project source sealed into a project review workflow.
type ReviewSource struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Hash         string `json:"-"`
	DecisionHash string `json:"-"`
}

// ReviewTask summarizes an open task included in a project review checklist.
type ReviewTask struct{ ID, Title, Status, Hash string }

// ReviewEntry represents a candidate evidence item presented to the project review planner.
type ReviewEntry struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	Kind     string      `json:"kind"`
	State    string      `json:"state,omitempty"`
	Heading  string      `json:"heading,omitempty"`
	Passage  string      `json:"passage,omitempty"`
	SourceID string      `json:"-"`
	Task     *ReviewTask `json:"-"`
}

// ReviewDocument holds the assembled project review checklist evidence and selected items.
type ReviewDocument struct {
	Body    string
	Entries []ReviewEntry
	Used    map[string]bool
	Tasks   map[string]string
}

// FileSnapshot captures an inspected local document's content, version hash, and directory identity.
type FileSnapshot struct {
	Body, Version, Identity string
	Mode                    uint32
}

var (
	// ErrAutomaticApprovalChanged indicates that user settings lowered automatic approval eligibility before execution.
	ErrAutomaticApprovalChanged = errors.New("Approval policy changed before execution")
	// ErrProviderReconnect indicates a provider credential requires user reconnection.
	ErrProviderReconnect = errors.New("reconnect required")
	// ErrBusy indicates a conflicting Google Calendar event occupies the requested window.
	ErrBusy = errors.New("This time conflicts with a calendar event")
	// ErrCodingApplyOverlap indicates another coding.apply run is already active or uncertain for the repository.
	ErrCodingApplyOverlap = errors.New("Another patch integration is already active for this repository")
)

// StageFor returns "uncertain" when recovering from an in-flight execution, or "failed" otherwise.
func StageFor(recovering bool) string {
	if recovering {
		return "uncertain"
	}
	return "failed"
}
