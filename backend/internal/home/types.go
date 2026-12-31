package home

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"continuum/internal/core"
	"continuum/internal/memory"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RequestFlight coordinates in-flight Home requests sharing a requestID.
type RequestFlight struct {
	Done chan struct{}
}

// FlightGate deduplicates concurrent Home requests with the same owner and requestID.
type FlightGate struct {
	mu      sync.Mutex
	flights map[string]*RequestFlight
}

// NewFlightGate initializes an empty FlightGate.
func NewFlightGate() *FlightGate {
	return &FlightGate{flights: map[string]*RequestFlight{}}
}

// Deps supplies external database, memory, workflow, model, and provider collaborators to the Home service.
type Deps struct {
	DB                        *pgxpool.Pool
	Client                    *http.Client
	Memory                    *memory.Service
	Flights                   *FlightGate
	Seal                      func(value []byte, binding string) []byte
	Unseal                    func(value []byte, binding string) ([]byte, error)
	LoadSettings              func(ctx context.Context, owner string) (core.Settings, error)
	WorkflowConnection        func(ctx context.Context, owner, provider string) (core.Connection, error)
	AccessToken               func(ctx context.Context, c core.Connection) (string, error)
	ProviderRequest           func(ctx context.Context, access, method, endpoint string, input, out any) error
	ReadApprovedDocument      func(ctx context.Context, owner, name string) (core.FileSnapshot, int, error)
	FileWritable              func(c core.Connection, name string, destructive bool) bool
	LoadComputerUsePolicy     func(ctx context.Context, owner string) (core.ComputerUsePolicy, error)
	EvaluateComputerUseGate   func(ctx context.Context, owner string, req core.ComputerUseActionRequest) (int, core.ComputerUseGateResult, error)
	CodingOwner               func(owner string) bool
	CodingSpool               func() string
	CodingRepos               func() []string
	LoadCodingRegistry        func() core.CodingRegistry
	LoadWorkflowPlan          func(ctx context.Context, tx pgx.Tx, owner, id string) (tools.WorkflowPlan, error)
	WorkflowEvidenceCurrent   func(ctx context.Context, tx pgx.Tx, owner string, p tools.WorkflowPlan) (bool, error)
	PrepareWorkflow           func(ctx context.Context, owner string, req tools.WorkflowInput, origin tools.WorkflowPreparation) (core.PreparedRecordResult, *core.ServiceError)
	GetWorkflow               func(ctx context.Context, owner, id string) (tools.WorkflowDetailView, *core.ServiceError)
	PlanRun                   func(ctx context.Context, owner string, req tools.RunInput) (tools.PlanRunResult, *core.ServiceError)
	GetRun                    func(ctx context.Context, owner, id string) (tools.RunDetailView, *core.ServiceError)
	LocalChatModel            func(ctx context.Context) (string, error)
	LocalModel                func(ctx context.Context, model string) error
	LocalInstalledChatModels  func(ctx context.Context) ([]string, error)
	ReviewModelDisclosure     func(owner, model, token, purpose, checkpoint string, messages []map[string]string, limit int) (*core.MemoryDisclosure, bool)
	ReserveModelCall          func(ctx context.Context, owner string, cfg core.Settings, disclosure *core.MemoryDisclosure) (int64, error)
	SendModelDisclosure       func(ctx context.Context, owner string, cfg core.Settings, disclosure *core.MemoryDisclosure, versions map[string]string, out any) (bool, error)
	RecordModelCall           func(ctx context.Context, owner string, id int64, tokens int, start time.Time, attempted, failed bool) error
	RecordModelCallDetailed   func(ctx context.Context, owner string, id int64, usage core.TokenUsage, start time.Time, attempted, failed bool) error
	RequestModel              func(ctx context.Context, client *http.Client, url, key string, payload, out any) error
	LoadMonitoringPreferences func(ctx context.Context, owner string) map[string]any
	ChooseChecklistPath       func(paths []string, message string) (string, bool)
}

// Service owns Continuum Home orchestration, thread CRUD, deterministic context lookup, and disclosure checkpoints.
type Service struct {
	deps Deps
}

// New constructs a Home Service with the supplied dependencies.
func New(deps Deps) *Service {
	if deps.Flights == nil {
		deps.Flights = NewFlightGate()
	}
	return &Service{deps: deps}
}

// Exchange represents one question/answer pair in Home conversation history.
type Exchange struct {
	Question, Answer string
}

// Input captures a POST /api/assistant/turn request payload.
type Input struct {
	Message, RecentEntity, Workflow, Run string
	Thread, ThreadID, Project, Title     string
	RequestID                            string
	// History is retained only for strict JSON compatibility; persisted home_turns are always authoritative.
	History                     []Exchange
	ReplyTo                     int64
	CloudConsent                bool
	Hosted                      bool
	CloudApproval, Continuation string
	DisclosureVersions          map[string]string `json:"-"`
	StatusRunFirst              bool              `json:"-"`
}

// Forget identifies a candidate memory item offered for confirmation before forgetting.
type Forget struct {
	ID          string `json:"id"`
	Source      string `json:"source,omitempty"`
	Statement   string `json:"statement"`
	SourceTitle string `json:"sourceTitle,omitempty"`
}

// Thread represents an assistant conversation thread.
type Thread struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Project string `json:"project,omitempty"`
}

// Item represents a structured list entry in an AssistantReply.
type Item struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	URL    string `json:"url,omitempty"`
	Task   string `json:"task,omitempty"`
}

// Work describes a next actionable task or GitHub issue returned by deterministic lookup.
type Work struct {
	Title      string `json:"title"`
	Task       string `json:"task,omitempty"`
	Repository string `json:"repository,omitempty"`
	Intent     string `json:"intent,omitempty"`
	URL        string `json:"url,omitempty"`
}

// AssistantReply is the structured response returned by deterministic lookup and Home turns.
type AssistantReply struct {
	Answer    string                `json:"answer"`
	Status    string                `json:"status,omitempty"`
	Items     []Item                `json:"items,omitempty"`
	Citations []memory.SearchResult `json:"citations,omitempty"`
	Context   *memory.SearchContext `json:"context,omitempty"`
	Warning   string                `json:"warning,omitempty"`
	Connect   bool                  `json:"connectCalendar,omitempty"`
	GitHub    bool                  `json:"connectGitHub,omitempty"`
	Work      *Work                 `json:"work,omitempty"`
	Workflow  string                `json:"workflow,omitempty"`
}

// ChecklistFollowup persists pending checklist disambiguation state inside a Home turn.
type ChecklistFollowup struct {
	Request  tools.WorkflowInput
	Paths    []string
	Replay   *tools.WorkflowHomeReplay
	UserGoal string
}

// Reply is the full response envelope returned by POST /api/assistant/turn and persisted in home_turns.
type Reply struct {
	AssistantReply
	Run              string                 `json:"run,omitempty"`
	TaskTitle        string                 `json:"taskTitle,omitempty"`
	Forget           *Forget                `json:"forget,omitempty"`
	View             string                 `json:"view,omitempty"`
	Question         bool                   `json:"question,omitempty"`
	Replaces         string                 `json:"replaces,omitempty"`
	Disclosure       *core.MemoryDisclosure `json:"cloudDisclosure,omitempty"`
	Continuation     string                 `json:"continuation,omitempty"`
	Thread           *Thread                `json:"thread,omitempty"`
	TurnID           int64                  `json:"turnId,omitempty"`
	HistoryScope     string                 `json:"-"`
	RequestID        string                 `json:"-"`
	Checklist        *ChecklistFollowup     `json:"-"`
	ForgetChoices    []string               `json:"-"`
	CitationVersions map[string]string      `json:"-"`
}

// Choice captures the model's structured capability selection for one Home step.
type Choice struct {
	Use, Text, Query, Project, Provider, Path, Period, View string
	Title, Category                                         string
	Checklist, CalendarTiming                               string
	Operation, Left, Right                                  string
	URL, HostID                                             string
	ObservationRunID, DOMHash, TargetSelector, Summary      string
	FormValues                                              map[string]string
	Sources                                                 []string
	Steps                                                   []tools.WorkflowStepInput
	Result                                                  int
	Present                                                 bool
	Tool, Task                                              string
	Payload                                                 tools.Action
}

// SearchObservation records a memory search result observed during a Home turn.
type SearchObservation struct {
	AssistantReply
	Results []memory.SearchResult `json:"results"`
}

// Observation records one capability invocation and its result inside toolResults.
type Observation struct {
	Capability string `json:"capability"`
	Result     any    `json:"result"`
}

// HostedStep records one verified hosted-inference read step inside a sealed continuation checkpoint.
type HostedStep struct {
	PayloadHash string
	Choice      Choice
	Tokens      *int
}

// Checkpoint captures the sealed multi-step hosted Home reasoning state across disclosure approvals.
type Checkpoint struct {
	Started  time.Time
	ID       string
	Model    string
	ThreadID string
	Steps    []HostedStep
}

// ProposalContext summarizes recipients, attendees, and repositories from an unapproved workflow for revise validation.
type ProposalContext struct {
	HasSend         bool
	HasDraft        bool
	HasCalendar     bool
	HasGitHub       bool
	HasCoding       bool
	SendRecipients  []string
	DraftRecipients []string
	Attendees       []string
	GitHubRepos     []string
	CodingRepos     []string
}

type storedTurn struct {
	ID       int64  `json:"id"`
	Question string `json:"question"`
	Reply    Reply  `json:"reply"`
}

type calendarEvent struct {
	ID, Summary, Description, Status, HTMLLink, Location, Updated, RecurringEventID, Transparency string
	Recurrence                                                                                    []string
	Start, End                                                                                    struct{ Date, DateTime, TimeZone string }
	Attendees                                                                                     []struct{ Email string }
}

type gitUser struct{ Login string }

type gitIssue struct {
	Number             int
	Title, Body, State string
	HTMLURL            string `json:"html_url"`
	UpdatedAt          string `json:"updated_at"`
	Assignees          []gitUser
	PullRequest        *struct{ MergedAt *string } `json:"pull_request"`
}

const calendarBase = "https://www.googleapis.com/calendar/v3"
const ghBase = "https://api.github.com"

var _ = json.Marshal
