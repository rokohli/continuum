package tools

import "continuum/internal/core"

// FileAction describes the target file paths, integrity hashes, and preview metadata for file.* tools.
type FileAction struct {
	Path               string `json:"path"`
	Destination        string `json:"destination,omitempty"`
	Previous           string `json:"previous"`
	Expected           string `json:"expected"`
	Parent             string `json:"parent"`
	DestinationParent  string `json:"destinationParent,omitempty"`
	Grant              string `json:"grant"`
	DisplayPath        string `json:"displayPath"`
	DisplayDestination string `json:"displayDestination,omitempty"`
	Diff               string `json:"diff"`
	Consequence        string `json:"consequence"`
	Restores           string `json:"restores,omitempty"`
}

// SettingsAction describes non-escalating preference updates permitted via settings.update.
type SettingsAction struct {
	Timezone          string             `json:"timezone,omitempty"`
	WeekdayHours      *core.WeekdayHours `json:"weekdayHours,omitempty"`
	ResetWeekdayHours bool               `json:"resetWeekdayHours,omitempty"`
	SyncMinutes       int                `json:"syncMinutes,omitempty"`
	RetentionDays     int                `json:"retentionDays,omitempty"`
	CodingMinutes     int                `json:"codingMinutes,omitempty"`
	CodingProvider    string             `json:"codingProvider,omitempty"`
}

// Action holds the canonical wire payload for all 21 registered Continuum tools.
type Action struct {
	Status         string          `json:"status,omitempty"`
	To             string          `json:"to,omitempty"`
	Subject        string          `json:"subject,omitempty"`
	Body           string          `json:"body,omitempty"`
	Title          string          `json:"title,omitempty"`
	Repository     string          `json:"repository,omitempty"`
	Number         string          `json:"number,omitempty"`
	Thread         string          `json:"thread,omitempty"`
	ReplyTo        string          `json:"replyTo,omitempty"`
	Calendar       string          `json:"calendar,omitempty"`
	EventID        string          `json:"eventId,omitempty"`
	Start          string          `json:"start,omitempty"`
	End            string          `json:"end,omitempty"`
	Timezone       string          `json:"timezone,omitempty"`
	Attendees      []string        `json:"attendees,omitempty"`
	Agent          string          `json:"agent,omitempty"`
	Model          string          `json:"model,omitempty"`
	WireModel      string          `json:"wireModel,omitempty"`
	FallbackAgent  string          `json:"fallbackAgent,omitempty"`
	FallbackModel  string          `json:"fallbackModel,omitempty"`
	ProjectContext string          `json:"projectContext,omitempty"`
	Intent         string          `json:"intent,omitempty"`
	Prompt         string          `json:"prompt,omitempty"`
	Base           string          `json:"base,omitempty"`
	Minutes        int             `json:"minutes,omitempty"`
	Expected       string          `json:"expected,omitempty"`
	SourceRunID    string          `json:"sourceRunId,omitempty"`
	ArtifactDigest string          `json:"artifactDigest,omitempty"`
	ArtifactBytes  int             `json:"artifactBytes,omitempty"`
	ArtifactFiles  []string        `json:"artifactFiles,omitempty"`
	File           *FileAction     `json:"file,omitempty"`
	Settings       *SettingsAction `json:"settings,omitempty"`
	URL              string            `json:"url,omitempty"`
	HostID           string            `json:"hostId,omitempty"`
	ProfileID        string            `json:"profileId,omitempty"`
	ObservationRunID string            `json:"observationRunId,omitempty"`
	DOMHash          string            `json:"domHash,omitempty"`
	TargetSelector   string            `json:"targetSelector,omitempty"`
	FormValues       map[string]string `json:"formValues,omitempty"`
	ActionHash       string            `json:"actionHash,omitempty"`

	RepositoryID      int64 `json:"repositoryId,omitempty"`
	RepositoryOwnerID int64 `json:"repositoryOwnerId,omitempty"`
}

// Category groups tools by functional domain.
type Category string

const (
	CategoryPersonal Category = "personal"
	CategoryCoding   Category = "coding"
	CategorySettings Category = "settings"
)

// FieldKind describes the JSON Schema type of a payload field.
type FieldKind string

const (
	FieldString      FieldKind = "string"
	FieldInteger     FieldKind = "integer"
	FieldBoolean     FieldKind = "boolean"
	FieldStringArray FieldKind = "array_string"
	FieldEnum        FieldKind = "enum"
	FieldObject      FieldKind = "object"
)

// FieldSpec describes a payload field for JSON Schema generation.
type FieldSpec struct {
	Name           string
	Kind           FieldKind
	Enum           []string
	MaxItems       int
	Nested         []FieldSpec
	NestedRequired []string
}

// UIFieldSpec describes a draft-sheet form field rendered in the frontend.
type UIFieldSpec struct {
	Key   string
	Label string
	Long  bool
}

// ToolSpec defines canonical capability, policy, validation, schema, and UI metadata for one tool.
type ToolSpec struct {
	Name               string
	Category           Category
	Provider           string
	Scope              string
	Description        string
	UILabel            string
	WorkflowAllowed    bool
	WorkflowPlanner    bool
	PlannerGroup       string
	HomeStandalone     bool
	InHomeSchema       bool
	LocalPolicy        bool
	FileAction         bool
	DestructiveFile    bool
	HasDurationMinutes bool
	HomeTaskRequired   bool
	PayloadFields      []FieldSpec
	HomeRequired       []string
	PlannerRequired    []string
	DraftFields        []UIFieldSpec
}
