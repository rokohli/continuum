package memory

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ContinueEmbedding signals the background worker that additional batches remain to embed.
var ContinueEmbedding = errors.New("More local embeddings are pending")

// SettingsView supplies the subset of user settings required by memory search and embedding.
type SettingsView struct {
	Timezone       string
	Inference      string
	Model          string
	EmbeddingModel string
	DailyCents     int
}

// ConnectionView supplies the subset of connection fields required by embedding eligibility.
type ConnectionView struct {
	Provider string
	Status   string
	HostSync bool
}

// EmbedStatusKey identifies an owner-scoped embedding status cache entry.
type EmbedStatusKey struct {
	Owner, Model string
	Dim          int
}

// EmbedStatusEntry stores cached embeddability counts validated by users.retrieval_revision.
type EmbedStatusEntry struct {
	Revision            int64
	TotalEmbeddable     int
	Matched             int
	MismatchedSameModel int
	OtherModelMismatch  bool
	Rebuilding          bool
}

// EmbedStatusCache holds per-owner retrieval embedding status snapshots in memory.
type EmbedStatusCache struct {
	Mu      sync.RWMutex
	Entries map[EmbedStatusKey]EmbedStatusEntry
}

// Deps wires external database, embedding, and model-synthesis collaborators into the memory service.
type Deps struct {
	DB                        *pgxpool.Pool
	LoadSettings              func(ctx context.Context, owner string) (SettingsView, error)
	LoadConnection            func(ctx context.Context, owner, id string) (ConnectionView, error)
	LocalModelIdentity        func(ctx context.Context, model string) (string, error)
	LocalModelIdentityWithDim func(ctx context.Context, model string) (string, int, error)
	Embedding                 func(ctx context.Context, model, text string) ([]float32, error)
	Embeddings                func(ctx context.Context, model string, texts []string) ([][]float32, error)
	EmbedStatus               *EmbedStatusCache
	Answer                    func(ctx context.Context, owner string, cfg SettingsView, question, status string, registry []AnswerEvidence, metrics *ModelAnswerMetrics, consent string, review **core.MemoryDisclosure) ([][]AnswerEvidence, error)
	QuickAssistant            func(ctx context.Context, owner, question, timezone string, started time.Time) (any, bool, error)
	IngestFiles               func(ctx context.Context, tx pgx.Tx, owner, id string, s Source) error
}

// Service owns memory ingestion, retrieval, provenance, decision resolution, projects, and agent memory.
type Service struct {
	deps Deps
}

// New constructs a memory Service with the supplied dependencies.
func New(deps Deps) *Service {
	return &Service{deps: deps}
}

type FileNote struct {
	Properties  map[string][]string `json:"properties,omitempty"`
	Links       []string            `json:"links,omitempty"`
	Attachments []string            `json:"attachments,omitempty"`
}

type ImportFact struct {
	Type, Quote, Project, Topic, State string
}

type Source struct {
	ID, Kind, Title, Body, URL string
	At                         time.Time
	Meta                       Metadata
	Deleted                    bool
}

type Metadata struct {
	Thread, From, To, MessageID, Repository, Calendar, Number, State, End, Start string
	FileProject                                                                  string       `json:",omitempty"`
	FilePath                                                                     string       `json:",omitempty"`
	FileHash, FileType                                                           string       `json:",omitempty"`
	FileSection                                                                  int          `json:",omitempty"`
	FilePage, FileStart, FileEnd                                                 int          `json:",omitempty"`
	FileNote                                                                     *FileNote    `json:",omitempty"`
	ProjectNote                                                                  string       `json:",omitempty"`
	ProjectFacts                                                                 []ImportFact `json:",omitempty"`
	People, Attachments, Recurrence                                              []string
	Outbound, Assigned, Review, Answered                                         bool
	SkipMailSuggestions                                                          bool `json:",omitempty"`
	CalendarFree                                                                 bool `json:",omitempty"`
}

type Candidate struct {
	Key, Title, Kind, Project, Status string
	Due                               *time.Time
	Confidence                        float32
}

type SearchResult struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Body        string            `json:"body"`
	URL         string            `json:"url"`
	Kind        string            `json:"kind"`
	Provider    string            `json:"provider"`
	At          *time.Time        `json:"occurred_at"`
	Evidence    []EvidenceSpan    `json:"evidence,omitempty"`
	Projects    *[]string         `json:"projects,omitempty"`
	Role        string            `json:"-"`
	State       string            `json:"-"`
	ProjectTags []string          `json:"-"`
	ProjectIDs  []string          `json:"-"`
	RawBody     string            `json:"-"`
	Correction  string            `json:"-"`
	Decisions   map[string]string `json:"-"`
	Version     string            `json:"-"`
}

type RetrievalMode struct {
	NoVector, NoLexical, NoResolution, NoSynthesis bool
}

type SearchMetrics struct {
	ContextUS    int64               `json:"context_us"`
	EmbeddingUS  int64               `json:"embedding_us"`
	RetrievalUS  int64               `json:"retrieval_us"`
	AssessmentUS int64               `json:"assessment_us"`
	TotalUS      int64               `json:"total_us"`
	Model        *ModelAnswerMetrics `json:"model,omitempty"`
}

type SearchInput struct {
	Question, Kind, Provider, Entity, RecentEntity string
	From, To                                       *time.Time
	CloudConsent, Diagnostics, Assistant           bool
	CloudApproval                                  string
	Conversations                                  []string
	DisclosureVersions                             map[string]string `json:"-"`
	PriorProject                                   string            `json:"-"`
	PriorProjectOnlyRanks                          bool              `json:"-"`
}

type SearchResponse struct {
	SearchEvidence
	Results         []SearchResult         `json:"results"`
	Context         SearchContext          `json:"context"`
	Warning         string                 `json:"warning"`
	FallbackReason  string                 `json:"fallback_reason,omitempty"`
	RetrievalStatus string                 `json:"retrieval_status,omitempty"`
	Diagnostics     *SearchMetrics         `json:"diagnostics,omitempty"`
	Disclosure      *core.MemoryDisclosure `json:"cloudDisclosure,omitempty"`
}

type KnowledgeCaptureInput struct {
	Statement string
	Title     string
	Category  string
	Kind      string
	Project   string
	Origin    string
	Extractor string
	Role      string
	ThreadID  string
	TurnID    int64
}

type CapturedKnowledge struct {
	ID          string          `json:"id"`
	SourceID    string          `json:"source"`
	SourceTitle string          `json:"source_title"`
	URL         string          `json:"url"`
	Statement   string          `json:"statement"`
	Category    string          `json:"category"`
	Provenance  string          `json:"provenance"`
	ProjectID   string          `json:"project_id,omitempty"`
	ProjectName string          `json:"project_name,omitempty"`
	Raw         json.RawMessage `json:"-"`
}

type SearchEntity struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Match  string `json:"match,omitempty"`
	Source string `json:"source,omitempty"`
}

type SearchContext struct {
	Method    string         `json:"method"`
	Projects  []SearchEntity `json:"projects,omitempty"`
	Ambiguous bool           `json:"ambiguous,omitempty"`
	terms     []string
	catalog   map[string]SearchEntity
}

func (s SearchContext) IDs() []string {
	ids := make([]string, 0, len(s.Projects))
	for _, e := range s.Projects {
		ids = append(ids, e.ID)
	}
	return ids
}

func (s SearchContext) Catalog() map[string]SearchEntity {
	return s.catalog
}
