package memory

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

const restoreRequestOverheadBytes = 64 << 10

var (
	fileSectionRE = regexp.MustCompile(`^[0-9]{1,8}$`)
	factKeyNormRE = regexp.MustCompile(`[[:space:][:punct:]]+`)

	validRestoreProviders = map[string]bool{
		"demo": true, "gmail": true, "github": true, "calendar": true,
		"chatgpt": true, "claude": true, "files": true,
		"codex": true, "claude-code": true, "cursor": true, "grok": true, "antigravity": true,
		"continuum": true,
	}
	validRestoreSourceKinds = map[string]bool{
		"mail": true, "event": true, "decision": true, "issue": true, "pull": true,
		"commit": true, "comment": true, "repository": true, "local_file": true,
		"ai_conversation": true, "ai_summary": true, "user_note": true,
		"agent_handoff": true, "agent_decision": true,
	}
	validRestoreEntityKinds = map[string]bool{
		"person": true, "project": true, "repository": true, "calendar": true, "organization": true,
	}
	validRestoreCategories = map[string]bool{
		"episodic": true, "semantic": true, "operational": true, "preference": true,
	}
	validRestoreProvenance = map[string]bool{
		"provider": true, "observed_statement": true, "inference": true,
		"user": true, "assistant_claim": true, "extracted": true, "agent_reported": true,
	}
	validRestoreDecisionStates = map[string]bool{
		"": true, "proposal": true, "approved": true, "replacement": true,
	}
	validRestoreResolutions = map[string]bool{
		"": true, "proposal": true, "current": true, "superseded": true, "needs_review": true,
	}
	validRestoreRelationships = map[string]bool{
		"confirmed": true, "references": true, "import": true, "agent_reported": true,
	}
	validRestoreFactTypes = map[string]bool{
		"": true, "decision": true, "backlog_item": true, "preference": true,
		"project": true, "relationship": true, "event": true, "commitment": true,
		"fact": true, "status": true, "objective": true, "goal": true,
		"blocker": true, "risk": true, "deadline": true, "constraint": true,
	}

	restoreExcludedCategories = []string{
		"Original raw source bodies",
		"Provider credentials and OAuth tokens",
		"External connections and sync state",
		"Workflow state and approvals",
		"Run and execution history",
		"Note attachments and links outside this project",
	}
)

type ProjectRestoreRequest struct {
	Snapshot        json.RawMessage `json:"snapshot"`
	ConflictMode    string          `json:"conflictMode"`
	DryRun          *bool           `json:"dryRun"`
	TargetProjectID string          `json:"targetProjectId"`
}

type PortableProjectSnapshot struct {
	Version           *int                   `json:"version"`
	RestorationLimits string                 `json:"restoration_limits"`
	Project           *PortableProject       `json:"project"`
	Sources           []PortableSource       `json:"sources"`
	Memories          []PortableMemory       `json:"memories"`
	Entities          []PortableEntity       `json:"entities"`
	Relationships     []PortableRelationship `json:"relationships"`
	NoteLinks         []PortableNoteLink     `json:"note_links"`
}

type PortableProject struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type PortableSource struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"`
	Title        string     `json:"title"`
	Provider     string     `json:"provider"`
	OccurredAt   *time.Time `json:"occurred_at"`
	FilePath     *string    `json:"file_path"`
	FileSection  *string    `json:"file_section"`
	AgentSummary *string    `json:"agent_summary"`
	AgentState   *string    `json:"agent_state"`
}

type PortableMemory struct {
	ID            string     `json:"id"`
	Source        string     `json:"source"`
	Category      string     `json:"category"`
	Statement     string     `json:"statement"`
	Provenance    string     `json:"provenance"`
	Confidence    *float64   `json:"confidence"`
	Extractor     string     `json:"extractor"`
	CreatedAt       *time.Time `json:"created_at"`
	FactKey         string     `json:"fact_key,omitempty"`
	FactType        string     `json:"fact_type"`
	FactTopic     string     `json:"fact_topic"`
	FactProject     *string    `json:"fact_project,omitempty"`
	FactAt        *time.Time `json:"fact_at"`
	DecisionState   string     `json:"decision_state"`
	Resolution      *string    `json:"resolution"`
	Replacement     *string    `json:"replacement"`
	OwnerSuperseded bool       `json:"owner_superseded,omitempty"`
}

type PortableEntity struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type PortableRelationship struct {
	Source       string `json:"source"`
	Entity       string `json:"entity"`
	Relationship string `json:"relationship"`
}

type PortableNoteLink struct {
	Source        string `json:"source"`
	RelatedSource string `json:"related_source"`
}

type RestoreEntityCount struct {
	Create   int `json:"create"`
	Skip     int `json:"skip"`
	Conflict int `json:"conflict"`
}

type RestoreCounts struct {
	Sources       RestoreEntityCount `json:"sources"`
	Memories      RestoreEntityCount `json:"memories"`
	Entities      RestoreEntityCount `json:"entities"`
	Relationships RestoreEntityCount `json:"relationships"`
	NoteLinks     RestoreEntityCount `json:"noteLinks"`
}

type RestoreProjectSummary struct {
	Action   string `json:"action"`
	SourceID string `json:"sourceId"`
	TargetID string `json:"targetId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type RestoreConflict struct {
	Type       string `json:"type"`
	SourceID   string `json:"sourceId"`
	ExistingID string `json:"existingId,omitempty"`
	Detail     string `json:"detail"`
}

type RestoreIDMap struct {
	Project  map[string]string `json:"project"`
	Entities map[string]string `json:"entities"`
	Sources  map[string]string `json:"sources"`
	Memories map[string]string `json:"memories"`
}

type ProjectRestoreResult struct {
	Valid        bool                  `json:"valid"`
	DryRun       bool                  `json:"dryRun"`
	ConflictMode string                `json:"conflictMode"`
	Project      RestoreProjectSummary `json:"project"`
	Counts       RestoreCounts         `json:"counts"`
	IDMap        RestoreIDMap          `json:"idMap"`
	Conflicts    []RestoreConflict     `json:"conflicts"`
	Warnings     []string              `json:"warnings"`
	Excluded     []string              `json:"excluded"`
}

func newRestoreUUID() string {
	b := core.RandBytes(16)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func normalizedFactKey(statement string) string {
	// Match SQL writers: md5(regexp_replace(lower(btrim(statement)),'[[:space:][:punct:]]+',' ','g')).
	// Do not re-trim after replacement, since trailing punctuation becomes a trailing space.
	norm := factKeyNormRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(statement)), " ")
	sum := md5.Sum([]byte(norm))
	return hex.EncodeToString(sum[:])
}

func strictDecodeJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func hasNullByte(s string) bool { return strings.ContainsRune(s, 0) }

// ValidatePortableSnapshot strictly validates a v1 portable project snapshot envelope.
func ValidatePortableSnapshot(raw []byte) (*PortableProjectSnapshot, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("Snapshot must be a JSON object")
	}
	if len(raw) > ProjectExportBytes {
		return nil, errors.New("Snapshot exceeds the 1 MiB limit")
	}
	var snap PortableProjectSnapshot
	if err := strictDecodeJSON(trimmed, &snap); err != nil {
		return nil, errors.New("Snapshot contains invalid or disallowed fields")
	}
	if snap.Version == nil || *snap.Version != 1 {
		return nil, errors.New("Snapshot version must be 1")
	}
	if len(snap.RestorationLimits) > 2000 || core.HasControlOrBidi(false, snap.RestorationLimits) {
		return nil, errors.New("Invalid restoration_limits field")
	}
	if snap.Project == nil {
		return nil, errors.New("Snapshot project is required")
	}
	snap.Project.Name = strings.TrimSpace(snap.Project.Name)
	if !core.UUIDRE.MatchString(snap.Project.ID) {
		return nil, errors.New("Snapshot project ID must be a valid UUID")
	}
	if snap.Project.Kind != "project" && snap.Project.Kind != "repository" {
		return nil, errors.New("Snapshot project kind must be project or repository")
	}
	if snap.Project.Name == "" || len(snap.Project.Name) > 120 || core.HasControlOrBidi(false, snap.Project.Name) {
		return nil, errors.New("Snapshot project name must be 1-120 printable characters")
	}

	totalRecords := len(snap.Sources) + len(snap.Memories) + len(snap.Entities) + len(snap.Relationships) + len(snap.NoteLinks)
	if totalRecords > ProjectExportRecords {
		return nil, errors.New("Snapshot exceeds the 1,000 record limit")
	}

	sourceIDs := make(map[string]PortableSource, len(snap.Sources))
	for i := range snap.Sources {
		src := &snap.Sources[i]
		if !core.UUIDRE.MatchString(src.ID) {
			return nil, fmt.Errorf("Source %d has an invalid UUID", i)
		}
		if _, dup := sourceIDs[src.ID]; dup {
			return nil, fmt.Errorf("Duplicate source ID %s", src.ID)
		}
		if !validRestoreSourceKinds[src.Kind] {
			return nil, fmt.Errorf("Source %s has an invalid kind", src.ID)
		}
		if !validRestoreProviders[src.Provider] {
			return nil, fmt.Errorf("Source %s has an invalid provider", src.ID)
		}
		if len(src.Title) > 1000 || hasNullByte(src.Title) {
			return nil, fmt.Errorf("Source %s has an invalid title", src.ID)
		}
		if src.FilePath != nil && *src.FilePath != "" {
			if len(*src.FilePath) > 1024 || core.HasControlOrBidi(false, *src.FilePath) {
				return nil, fmt.Errorf("Source %s has an invalid file_path", src.ID)
			}
		}
		if src.FileSection != nil && *src.FileSection != "" {
			if !fileSectionRE.MatchString(*src.FileSection) {
				return nil, fmt.Errorf("Source %s has an invalid file_section", src.ID)
			}
		}
		if src.AgentSummary != nil && (len(*src.AgentSummary) > 12000 || hasNullByte(*src.AgentSummary)) {
			return nil, fmt.Errorf("Source %s has an invalid agent_summary", src.ID)
		}
		state := ""
		if src.AgentState != nil {
			state = *src.AgentState
		}
		switch src.Kind {
		case "agent_handoff":
			if state != "" && state != "agent_reported" {
				return nil, fmt.Errorf("Source %s agent_state must be agent_reported", src.ID)
			}
		case "agent_decision":
			if state != "" && state != "proposed" {
				return nil, fmt.Errorf("Source %s agent_state must be proposed", src.ID)
			}
		default:
			if state != "" {
				return nil, fmt.Errorf("Source %s must not set agent_state", src.ID)
			}
		}
		sourceIDs[src.ID] = *src
	}

	entityIDs := make(map[string]PortableEntity, len(snap.Entities))
	for i := range snap.Entities {
		ent := &snap.Entities[i]
		if !core.UUIDRE.MatchString(ent.ID) {
			return nil, fmt.Errorf("Entity %d has an invalid UUID", i)
		}
		if _, dup := entityIDs[ent.ID]; dup {
			return nil, fmt.Errorf("Duplicate entity ID %s", ent.ID)
		}
		if !validRestoreEntityKinds[ent.Kind] {
			return nil, fmt.Errorf("Entity %s has an invalid kind", ent.ID)
		}
		ent.Name = strings.TrimSpace(ent.Name)
		if ent.Name == "" || len(ent.Name) > 320 || core.HasControlOrBidi(false, ent.Name) {
			return nil, fmt.Errorf("Entity %s has an invalid name", ent.ID)
		}
		if ent.ID == snap.Project.ID {
			if ent.Kind != snap.Project.Kind || !strings.EqualFold(ent.Name, snap.Project.Name) {
				return nil, errors.New("Snapshot project entity does not match project metadata")
			}
		}
		entityIDs[ent.ID] = *ent
	}

	memoryIDs := make(map[string]PortableMemory, len(snap.Memories))
	for i := range snap.Memories {
		mem := &snap.Memories[i]
		if !core.UUIDRE.MatchString(mem.ID) {
			return nil, fmt.Errorf("Memory %d has an invalid UUID", i)
		}
		if _, dup := memoryIDs[mem.ID]; dup {
			return nil, fmt.Errorf("Duplicate memory ID %s", mem.ID)
		}
		if !core.UUIDRE.MatchString(mem.Source) {
			return nil, fmt.Errorf("Memory %s has an invalid source UUID", mem.ID)
		}
		if _, ok := sourceIDs[mem.Source]; !ok {
			return nil, fmt.Errorf("Memory %s references missing source %s", mem.ID, mem.Source)
		}
		if !validRestoreCategories[mem.Category] {
			return nil, fmt.Errorf("Memory %s has an invalid category", mem.ID)
		}
		mem.Statement = strings.TrimSpace(mem.Statement)
		if mem.Statement == "" || len(mem.Statement) > 12000 || hasNullByte(mem.Statement) {
			return nil, fmt.Errorf("Memory %s has an invalid statement", mem.ID)
		}
		if !validRestoreProvenance[mem.Provenance] {
			return nil, fmt.Errorf("Memory %s has an invalid provenance", mem.ID)
		}
		if mem.Confidence == nil || math.IsNaN(*mem.Confidence) || math.IsInf(*mem.Confidence, 0) || *mem.Confidence < 0 || *mem.Confidence > 1 {
			return nil, fmt.Errorf("Memory %s confidence must be between 0 and 1", mem.ID)
		}
		if len(mem.Extractor) > 200 || hasNullByte(mem.Extractor) {
			return nil, fmt.Errorf("Memory %s has an invalid extractor", mem.ID)
		}
		if len(mem.FactKey) > 240 || hasNullByte(mem.FactKey) {
			return nil, fmt.Errorf("Memory %s has an invalid fact_key", mem.ID)
		}
		if !validRestoreFactTypes[mem.FactType] {
			return nil, fmt.Errorf("Memory %s has an invalid fact_type", mem.ID)
		}
		if len(mem.FactTopic) > 240 || hasNullByte(mem.FactTopic) {
			return nil, fmt.Errorf("Memory %s has an invalid fact_topic", mem.ID)
		}
		if !validRestoreDecisionStates[mem.DecisionState] {
			return nil, fmt.Errorf("Memory %s has an invalid decision_state", mem.ID)
		}
		if mem.Resolution != nil && !validRestoreResolutions[*mem.Resolution] {
			return nil, fmt.Errorf("Memory %s has an invalid resolution", mem.ID)
		}
		if mem.Replacement != nil && *mem.Replacement != "" {
			if !core.UUIDRE.MatchString(*mem.Replacement) {
				return nil, fmt.Errorf("Memory %s has an invalid replacement UUID", mem.ID)
			}
			if *mem.Replacement == mem.ID {
				return nil, fmt.Errorf("Memory %s cannot replace itself", mem.ID)
			}
		}
		memoryIDs[mem.ID] = *mem
	}

	// Validate replacement references and reject cycles using 3-color DFS.
	for _, mem := range snap.Memories {
		if mem.Replacement != nil && *mem.Replacement != "" {
			if _, ok := memoryIDs[*mem.Replacement]; !ok {
				return nil, fmt.Errorf("Memory %s references missing replacement %s", mem.ID, *mem.Replacement)
			}
		}
	}
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	visitState := make(map[string]int, len(snap.Memories))
	var checkCycle func(id string) error
	checkCycle = func(id string) error {
		visitState[id] = visiting
		if rep := memoryIDs[id].Replacement; rep != nil && *rep != "" {
			switch visitState[*rep] {
			case visiting:
				return fmt.Errorf("Memory replacement cycle detected involving %s", id)
			case unvisited:
				if err := checkCycle(*rep); err != nil {
					return err
				}
			}
		}
		visitState[id] = visited
		return nil
	}
	for _, mem := range snap.Memories {
		if visitState[mem.ID] == unvisited {
			if err := checkCycle(mem.ID); err != nil {
				return nil, err
			}
		}
	}

	for i, rel := range snap.Relationships {
		if !core.UUIDRE.MatchString(rel.Source) {
			return nil, fmt.Errorf("Relationship %d has an invalid source UUID", i)
		}
		if !core.UUIDRE.MatchString(rel.Entity) {
			return nil, fmt.Errorf("Relationship %d has an invalid entity UUID", i)
		}
		if _, ok := sourceIDs[rel.Source]; !ok {
			return nil, fmt.Errorf("Relationship %d references missing source %s", i, rel.Source)
		}
		if _, ok := entityIDs[rel.Entity]; !ok && rel.Entity != snap.Project.ID {
			return nil, fmt.Errorf("Relationship %d references missing entity %s", i, rel.Entity)
		}
		if !validRestoreRelationships[rel.Relationship] {
			return nil, fmt.Errorf("Relationship %d has an invalid relationship type", i)
		}
	}

	for i, nl := range snap.NoteLinks {
		if !core.UUIDRE.MatchString(nl.Source) || !core.UUIDRE.MatchString(nl.RelatedSource) {
			return nil, fmt.Errorf("Note link %d has an invalid UUID", i)
		}
		if nl.Source == nl.RelatedSource {
			return nil, fmt.Errorf("Note link %d cannot reference itself", i)
		}
		if _, ok := sourceIDs[nl.Source]; !ok {
			return nil, fmt.Errorf("Note link %d references missing source %s", i, nl.Source)
		}
		if _, ok := sourceIDs[nl.RelatedSource]; !ok {
			return nil, fmt.Errorf("Note link %d references missing related_source %s", i, nl.RelatedSource)
		}
	}

	return &snap, nil
}

func (s *Service) ProjectRestore(w http.ResponseWriter, r *http.Request, owner string) {
	rawBody, err := core.ReadBounded(r.Body, ProjectExportBytes+restoreRequestOverheadBytes)
	if err != nil {
		core.Fail(w, 400, "Restore request exceeds the 1 MiB snapshot limit")
		return
	}
	var req ProjectRestoreRequest
	if err := strictDecodeJSON(rawBody, &req); err != nil {
		core.Fail(w, 400, "Invalid restore request body")
		return
	}
	conflictMode := strings.TrimSpace(req.ConflictMode)
	if conflictMode == "" {
		conflictMode = "report"
	}
	switch conflictMode {
	case "report", "skip", "new-copy":
	default:
		core.Fail(w, 400, "Choose report, skip, or new-copy for conflictMode")
		return
	}
	dryRun := true
	if req.DryRun != nil {
		dryRun = *req.DryRun
	}
	targetProjectID := strings.TrimSpace(req.TargetProjectID)
	if targetProjectID != "" && !core.UUIDRE.MatchString(targetProjectID) {
		core.Fail(w, 400, "Invalid targetProjectId")
		return
	}
	snap, err := ValidatePortableSnapshot(req.Snapshot)
	if err != nil {
		core.Fail(w, 400, err.Error())
		return
	}

	ctx := r.Context()
	// Always plan inside a read-only transaction for dry-run so writes are impossible.
	var tx pgx.Tx
	if dryRun {
		tx, err = s.deps.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	} else {
		tx, err = s.deps.DB.Begin(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)

	if !dryRun {
		if err = core.LockOwner(ctx, tx, owner); err != nil {
			core.Internal(w, err)
			return
		}
	}

	res, status, err := executeProjectRestore(ctx, tx, owner, snap, conflictMode, dryRun, targetProjectID)
	if err != nil {
		core.Internal(w, err)
		return
	}
	if status != 200 {
		if status == 409 {
			core.Encode(w, 409, res)
			return
		}
		core.Fail(w, status, res.Warnings[0])
		return
	}
	if !dryRun {
		if err = tx.Commit(ctx); err != nil {
			core.Internal(w, err)
			return
		}
	}
	core.Encode(w, 200, res)
}

func disambiguateName(base string, maxLen int, exists func(candidate string) (bool, error)) (string, error) {
	for n := 1; ; n++ {
		suffix := " (copy)"
		if n > 1 {
			suffix = fmt.Sprintf(" (copy %d)", n)
		}
		stem := core.Truncate(base, maxLen-len(suffix))
		candidate := strings.TrimSpace(stem) + suffix
		taken, err := exists(candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
}

func findOwnerEntity(ctx context.Context, tx pgx.Tx, owner, id, kind, identifier string) (existingID, existingName string, found bool, err error) {
	err = tx.QueryRow(ctx, `SELECT id::text, name FROM entities
 WHERE owner=$1 AND (id=$2::uuid OR (kind=$3 AND identifier=$4))
 ORDER BY (id=$2::uuid) DESC LIMIT 1`, owner, id, kind, identifier).Scan(&existingID, &existingName)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return existingID, existingName, true, nil
}

func uuidTakenByOtherOwner(ctx context.Context, tx pgx.Tx, table, owner, id string) (bool, error) {
	var query string
	switch table {
	case "entities":
		query = `SELECT EXISTS(SELECT 1 FROM entities WHERE id=$1::uuid AND owner<>$2::uuid)`
	case "sources":
		query = `SELECT EXISTS(SELECT 1 FROM sources WHERE id=$1::uuid AND owner<>$2::uuid)`
	case "memories":
		query = `SELECT EXISTS(SELECT 1 FROM memories WHERE id=$1::uuid AND owner<>$2::uuid)`
	default:
		return false, fmt.Errorf("unknown table %s", table)
	}
	var taken bool
	err := tx.QueryRow(ctx, query, id, owner).Scan(&taken)
	return taken, err
}

func executeProjectRestore(ctx context.Context, tx pgx.Tx, owner string, snap *PortableProjectSnapshot, conflictMode string, dryRun bool, targetProjectID string) (ProjectRestoreResult, int, error) {
	res := ProjectRestoreResult{
		Valid:        true,
		DryRun:       dryRun,
		ConflictMode: conflictMode,
		IDMap: RestoreIDMap{
			Project:  map[string]string{},
			Entities: map[string]string{},
			Sources:  map[string]string{},
			Memories: map[string]string{},
		},
		Conflicts: []RestoreConflict{},
		Warnings:  []string{},
		Excluded:  append([]string{}, restoreExcludedCategories...),
	}

	// Look up the owner's internal continuum connection (create only on write).
	var continuumConnID string
	err := tx.QueryRow(ctx, `SELECT id::text FROM connections WHERE owner=$1 AND provider='continuum'`, owner).Scan(&continuumConnID)
	if errors.Is(err, pgx.ErrNoRows) {
		continuumConnID = ""
	} else if err != nil {
		return res, 500, err
	}

	// Track identifiers reserved within this restore transaction to prevent intra-batch collisions.
	usedEntityKeys := map[string]bool{}
	entityKey := func(kind, name string) string { return kind + "\x00" + strings.ToLower(strings.TrimSpace(name)) }

	entityExistsForOwner := func(kind, name string) (bool, error) {
		if usedEntityKeys[entityKey(kind, name)] {
			return true, nil
		}
		var exists bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM entities WHERE owner=$1 AND kind=$2 AND identifier=$3)`,
			owner, kind, strings.ToLower(strings.TrimSpace(name))).Scan(&exists)
		return exists, err
	}

	pickFreeName := func(kind, base string, maxLen int) (string, error) {
		return disambiguateName(base, maxLen, func(candidate string) (bool, error) {
			return entityExistsForOwner(kind, candidate)
		})
	}

	// 1. Plan Project
	projectAction := "create"
	projectTargetID := snap.Project.ID
	projectTargetName := snap.Project.Name
	projectTargetKind := snap.Project.Kind
	projectCreateRow := false
	projectConflict := false

	if targetProjectID != "" {
		err = tx.QueryRow(ctx, `SELECT name, kind FROM entities WHERE owner=$1 AND id=$2::uuid AND kind IN('project','repository')`,
			owner, targetProjectID).Scan(&projectTargetName, &projectTargetKind)
		if errors.Is(err, pgx.ErrNoRows) {
			res.Warnings = []string{"Target project not found"}
			return res, 404, nil
		}
		if err != nil {
			return res, 500, err
		}
		projectAction = "target"
		projectTargetID = targetProjectID
	} else {
		existingID, existingName, found, err := findOwnerEntity(ctx, tx, owner, snap.Project.ID, snap.Project.Kind, strings.ToLower(snap.Project.Name))
		if err != nil {
			return res, 500, err
		}
		if found {
			projectConflict = true
			res.Conflicts = append(res.Conflicts, RestoreConflict{
				Type:       "project_exists",
				SourceID:   snap.Project.ID,
				ExistingID: existingID,
				Detail:     fmt.Sprintf("Project %q already exists (%s)", existingName, existingID),
			})
			switch conflictMode {
			case "report":
				projectAction = "conflict"
				projectTargetID = existingID
				projectTargetName = existingName
			case "skip":
				projectAction = "skip"
				projectTargetID = existingID
				projectTargetName = existingName
			case "new-copy":
				projectAction = "create"
				projectTargetID = newRestoreUUID()
				projectTargetName, err = pickFreeName(snap.Project.Kind, snap.Project.Name, 120)
				if err != nil {
					return res, 500, err
				}
				projectCreateRow = true
			}
		} else {
			taken, err := uuidTakenByOtherOwner(ctx, tx, "entities", owner, projectTargetID)
			if err != nil {
				return res, 500, err
			}
			if taken {
				projectTargetID = newRestoreUUID()
			}
			projectCreateRow = true
		}
	}
	usedEntityKeys[entityKey(projectTargetKind, projectTargetName)] = true
	res.IDMap.Project[snap.Project.ID] = projectTargetID
	res.IDMap.Entities[snap.Project.ID] = projectTargetID
	res.Project = RestoreProjectSummary{
		Action:   projectAction,
		SourceID: snap.Project.ID,
		TargetID: projectTargetID,
		Name:     projectTargetName,
		Kind:     projectTargetKind,
	}

	// 2. Plan Entities
	type plannedEntity struct {
		sourceID string
		targetID string
		kind     string
		name     string
		create   bool
	}
	plannedEntities := make([]plannedEntity, 0, len(snap.Entities)+1)
	if projectCreateRow {
		plannedEntities = append(plannedEntities, plannedEntity{
			sourceID: snap.Project.ID,
			targetID: projectTargetID,
			kind:     projectTargetKind,
			name:     projectTargetName,
			create:   true,
		})
	}
	for _, ent := range snap.Entities {
		if ent.ID == snap.Project.ID {
			if projectCreateRow {
				res.Counts.Entities.Create++
			} else if projectConflict && conflictMode == "report" {
				res.Counts.Entities.Conflict++
			} else {
				res.Counts.Entities.Skip++
			}
			continue
		}
		existingID, existingName, found, err := findOwnerEntity(ctx, tx, owner, ent.ID, ent.Kind, strings.ToLower(ent.Name))
		if err != nil {
			return res, 500, err
		}
		if found {
			res.Conflicts = append(res.Conflicts, RestoreConflict{
				Type:       "entity_exists",
				SourceID:   ent.ID,
				ExistingID: existingID,
				Detail:     fmt.Sprintf("%s %q already exists", ent.Kind, existingName),
			})
			switch conflictMode {
			case "report":
				res.IDMap.Entities[ent.ID] = existingID
				res.Counts.Entities.Conflict++
			case "skip":
				res.IDMap.Entities[ent.ID] = existingID
				res.Counts.Entities.Skip++
			case "new-copy":
				newID := newRestoreUUID()
				newName, err := pickFreeName(ent.Kind, ent.Name, 320)
				if err != nil {
					return res, 500, err
				}
				usedEntityKeys[entityKey(ent.Kind, newName)] = true
				res.IDMap.Entities[ent.ID] = newID
				res.Counts.Entities.Create++
				plannedEntities = append(plannedEntities, plannedEntity{
					sourceID: ent.ID, targetID: newID, kind: ent.Kind, name: newName, create: true,
				})
			}
			continue
		}
		if usedEntityKeys[entityKey(ent.Kind, ent.Name)] {
			// Intra-snapshot identifier collision for same kind; disambiguate cleanly.
			newName, err := pickFreeName(ent.Kind, ent.Name, 320)
			if err != nil {
				return res, 500, err
			}
			ent.Name = newName
		}
		newID := ent.ID
		taken, err := uuidTakenByOtherOwner(ctx, tx, "entities", owner, newID)
		if err != nil {
			return res, 500, err
		}
		if taken {
			newID = newRestoreUUID()
		}
		usedEntityKeys[entityKey(ent.Kind, ent.Name)] = true
		res.IDMap.Entities[ent.ID] = newID
		res.Counts.Entities.Create++
		plannedEntities = append(plannedEntities, plannedEntity{
			sourceID: ent.ID, targetID: newID, kind: ent.Kind, name: ent.Name, create: true,
		})
	}

	// 3. Plan Sources
	type plannedSource struct {
		snap     PortableSource
		targetID string
		remoteID string
		create   bool
	}
	plannedSources := make([]plannedSource, 0, len(snap.Sources))
	plannedSourceByID := make(map[string]plannedSource, len(snap.Sources))
	skippedSuppressed := map[string]bool{}
	existingSourceIDs := map[string]bool{}

	for _, src := range snap.Sources {
		remoteKey := "restore:" + src.ID
		var existingID string
		var suppressed bool
		if continuumConnID != "" {
			err = tx.QueryRow(ctx, `SELECT id::text, suppressed FROM sources
 WHERE owner=$1 AND (id=$2::uuid OR (connection=$3::uuid AND remote_id=$4))
 ORDER BY (id=$2::uuid) DESC LIMIT 1`, owner, src.ID, continuumConnID, remoteKey).Scan(&existingID, &suppressed)
		} else {
			err = tx.QueryRow(ctx, `SELECT id::text, suppressed FROM sources
 WHERE owner=$1 AND id=$2::uuid LIMIT 1`, owner, src.ID).Scan(&existingID, &suppressed)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return res, 500, err
		}
		if err == nil {
			existingSourceIDs[existingID] = true
			res.Conflicts = append(res.Conflicts, RestoreConflict{
				Type:       "source_exists",
				SourceID:   src.ID,
				ExistingID: existingID,
				Detail:     fmt.Sprintf("Source %q already exists", src.Title),
			})
			switch conflictMode {
			case "report":
				res.IDMap.Sources[src.ID] = existingID
				res.Counts.Sources.Conflict++
			case "skip":
				res.IDMap.Sources[src.ID] = existingID
				res.Counts.Sources.Skip++
				if suppressed {
					skippedSuppressed[src.ID] = true
					res.Warnings = append(res.Warnings, fmt.Sprintf("Source %s is suppressed locally; its existing state and links are preserved.", src.ID))
				}
			case "new-copy":
				newID := newRestoreUUID()
				ps := plannedSource{snap: src, targetID: newID, remoteID: "restore:" + newID, create: true}
				plannedSources = append(plannedSources, ps)
				plannedSourceByID[src.ID] = ps
				res.IDMap.Sources[src.ID] = newID
				res.Counts.Sources.Create++
			}
			continue
		}
		newID := src.ID
		taken, err := uuidTakenByOtherOwner(ctx, tx, "sources", owner, newID)
		if err != nil {
			return res, 500, err
		}
		if taken {
			newID = newRestoreUUID()
		}
		ps := plannedSource{snap: src, targetID: newID, remoteID: remoteKey, create: true}
		plannedSources = append(plannedSources, ps)
		plannedSourceByID[src.ID] = ps
		res.IDMap.Sources[src.ID] = newID
		res.Counts.Sources.Create++
	}

	// 4. Plan Memories
	type plannedMemory struct {
		snap         PortableMemory
		targetID     string
		targetSource string
		factKey      string
		factProject  string
		create       bool
	}
	plannedMemories := make([]plannedMemory, 0, len(snap.Memories))
	usedMemKeys := map[string]bool{}
	targetProjectIdentifier := strings.ToLower(strings.TrimSpace(projectTargetName))
	if !projectCreateRow {
		var existingIdentifier string
		if err = tx.QueryRow(ctx, `SELECT identifier FROM entities WHERE owner=$1 AND id=$2::uuid`, owner, projectTargetID).Scan(&existingIdentifier); err != nil {
			return res, 500, err
		}
		if idNorm := strings.ToLower(strings.TrimSpace(existingIdentifier)); idNorm != "" {
			targetProjectIdentifier = idNorm
		}
	}
	sourceProjectIdentifier := strings.ToLower(strings.TrimSpace(snap.Project.Name))
	resolveFactProject := func(raw *string) string {
		if raw == nil {
			return targetProjectIdentifier
		}
		fp := strings.ToLower(strings.TrimSpace(*raw))
		if fp == "" {
			return ""
		}
		if fp == sourceProjectIdentifier {
			return targetProjectIdentifier
		}
		return fp
	}

	for _, mem := range snap.Memories {
		targetSource := res.IDMap.Sources[mem.Source]
		if skippedSuppressed[mem.Source] {
			res.Counts.Memories.Skip++
			continue
		}
		fk := mem.FactKey
		if fk == "" {
			fk = normalizedFactKey(mem.Statement)
		}
		if existingSourceIDs[targetSource] && conflictMode == "skip" {
			var suppressed bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM memory_suppressions WHERE owner=$1 AND source=$2::uuid AND fact_key IN('',$3))`,
				owner, targetSource, fk).Scan(&suppressed); err != nil {
				return res, 500, err
			}
			if suppressed {
				res.Counts.Memories.Skip++
				continue
			}
		}
		var existingID string
		if existingSourceIDs[targetSource] {
			err = tx.QueryRow(ctx, `SELECT id::text FROM memories
 WHERE owner=$1 AND (id=$2::uuid OR (invalidated_at IS NULL AND source=$3::uuid AND category=$4 AND (fact_key=$5 OR statement=$6)))
 ORDER BY (id=$2::uuid) DESC LIMIT 1`, owner, mem.ID, targetSource, mem.Category, fk, mem.Statement).Scan(&existingID)
		} else {
			err = tx.QueryRow(ctx, `SELECT id::text FROM memories WHERE owner=$1 AND id=$2::uuid LIMIT 1`, owner, mem.ID).Scan(&existingID)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return res, 500, err
		}
		if err == nil {
			res.Conflicts = append(res.Conflicts, RestoreConflict{
				Type:       "memory_exists",
				SourceID:   mem.ID,
				ExistingID: existingID,
				Detail:     fmt.Sprintf("Memory %q already exists", core.Truncate(mem.Statement, 80)),
			})
			switch conflictMode {
			case "report":
				res.IDMap.Memories[mem.ID] = existingID
				res.Counts.Memories.Conflict++
			case "skip":
				res.IDMap.Memories[mem.ID] = existingID
				res.Counts.Memories.Skip++
			case "new-copy":
				newID := newRestoreUUID()
				memKey := fk
				if usedMemKeys[targetSource+"\x00"+mem.Category+"\x00"+memKey] {
					memKey = fk + ":" + newID[:8]
				} else if existingSourceIDs[targetSource] {
					var keyExists bool
					if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM memories WHERE owner=$1 AND source=$2::uuid AND category=$3 AND fact_key=$4 AND invalidated_at IS NULL)`,
						owner, targetSource, mem.Category, memKey).Scan(&keyExists); err != nil {
						return res, 500, err
					}
					if keyExists {
						memKey = fk + ":" + newID[:8]
					}
				}
				usedMemKeys[targetSource+"\x00"+mem.Category+"\x00"+memKey] = true
				res.IDMap.Memories[mem.ID] = newID
				res.Counts.Memories.Create++
				plannedMemories = append(plannedMemories, plannedMemory{
					snap: mem, targetID: newID, targetSource: targetSource, factKey: memKey, factProject: resolveFactProject(mem.FactProject), create: true,
				})
			}
			continue
		}
		newID := mem.ID
		taken, err := uuidTakenByOtherOwner(ctx, tx, "memories", owner, newID)
		if err != nil {
			return res, 500, err
		}
		if taken {
			newID = newRestoreUUID()
		}
		memKey := fk
		if usedMemKeys[targetSource+"\x00"+mem.Category+"\x00"+memKey] {
			memKey = fk + ":" + newID[:8]
		}
		usedMemKeys[targetSource+"\x00"+mem.Category+"\x00"+memKey] = true
		res.IDMap.Memories[mem.ID] = newID
		res.Counts.Memories.Create++
		plannedMemories = append(plannedMemories, plannedMemory{
			snap: mem, targetID: newID, targetSource: targetSource, factKey: memKey, factProject: resolveFactProject(mem.FactProject), create: true,
		})
	}

	// 5. Plan Relationships
	type plannedRelationship struct {
		sourceID     string
		entityID     string
		relationship string
	}
	plannedRels := make([]plannedRelationship, 0, len(snap.Relationships))
	seenRel := map[string]bool{}
	for _, rel := range snap.Relationships {
		if skippedSuppressed[rel.Source] {
			res.Counts.Relationships.Skip++
			continue
		}
		targetSrc := res.IDMap.Sources[rel.Source]
		targetEnt := res.IDMap.Entities[rel.Entity]
		if targetSrc == "" || targetEnt == "" {
			res.Counts.Relationships.Skip++
			continue
		}
		key := targetSrc + "\x00" + targetEnt + "\x00" + rel.Relationship
		if seenRel[key] {
			res.Counts.Relationships.Skip++
			continue
		}
		seenRel[key] = true
		if existingSourceIDs[targetSrc] {
			var skipRel bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM source_entities se
 WHERE se.owner=$1 AND se.source=$2::uuid AND se.entity=$3::uuid
 AND (se.relationship=$4 OR se.relationship='excluded')
 ) OR EXISTS(
 SELECT 1 FROM sources s
 JOIN entities e ON e.owner=s.owner AND e.id=$3::uuid
 WHERE s.owner=$1 AND s.id=$2::uuid
 AND coalesce((s.metadata->>'ProjectReviewed')::boolean,false)
 AND e.kind IN('project','repository')
 )`, owner, targetSrc, targetEnt, rel.Relationship).Scan(&skipRel); err != nil {
				return res, 500, err
			}
			if skipRel {
				res.Counts.Relationships.Skip++
				continue
			}
		}
		plannedRels = append(plannedRels, plannedRelationship{sourceID: targetSrc, entityID: targetEnt, relationship: rel.Relationship})
		res.Counts.Relationships.Create++
	}

	// 6. Plan Note Links (only attached onto newly created sources; never overwrite existing sources).
	noteLinkPathsBySource := map[string][]string{}
	noteLinkTargetsBySource := map[string][]string{}
	seenNoteLink := map[string]bool{}
	for _, nl := range snap.NoteLinks {
		if skippedSuppressed[nl.Source] || skippedSuppressed[nl.RelatedSource] {
			res.Counts.NoteLinks.Skip++
			continue
		}
		srcPlanned, creatingSrc := plannedSourceByID[nl.Source]
		if !creatingSrc || !srcPlanned.create {
			res.Counts.NoteLinks.Skip++
			continue
		}
		targetSrcID := res.IDMap.Sources[nl.RelatedSource]
		if targetSrcID == "" || targetSrcID == srcPlanned.targetID {
			res.Counts.NoteLinks.Skip++
			continue
		}
		edgeKey := srcPlanned.targetID + "\x00" + targetSrcID
		if seenNoteLink[edgeKey] {
			res.Counts.NoteLinks.Skip++
			continue
		}
		seenNoteLink[edgeKey] = true
		if targetPlanned, ok := plannedSourceByID[nl.RelatedSource]; ok && targetPlanned.snap.FilePath != nil && *targetPlanned.snap.FilePath != "" {
			noteLinkPathsBySource[nl.Source] = append(noteLinkPathsBySource[nl.Source], *targetPlanned.snap.FilePath)
		} else {
			var existingPath string
			if err = tx.QueryRow(ctx, `SELECT coalesce(metadata->>'FilePath','') FROM sources WHERE owner=$1 AND id=$2::uuid`, owner, targetSrcID).Scan(&existingPath); err == nil && existingPath != "" {
				noteLinkPathsBySource[nl.Source] = append(noteLinkPathsBySource[nl.Source], existingPath)
			}
		}
		noteLinkTargetsBySource[nl.Source] = append(noteLinkTargetsBySource[nl.Source], targetSrcID)
		res.Counts.NoteLinks.Create++
	}

	// Inform owner about key caveats in dry-run / result.
	if len(snap.Sources) > 0 {
		res.Warnings = append(res.Warnings, "Restored sources are stored as metadata stubs under your internal Continuum connection without external OAuth credentials or raw bodies.")
	}
	for _, src := range snap.Sources {
		if src.Kind == "agent_handoff" || src.Kind == "agent_decision" {
			res.Warnings = append(res.Warnings, "Agent handoffs and proposed decisions retain their unverified/proposed status and require owner review before promotion.")
			break
		}
	}

	// Abort before writing if report mode encounters any conflict on a live restore.
	if !dryRun && conflictMode == "report" && len(res.Conflicts) > 0 {
		return res, 409, nil
	}
	if dryRun {
		return res, 200, nil
	}

	// 7. Execute atomic writes.
	if len(plannedSources) > 0 {
		if _, err = tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'continuum','Continuum','paused') ON CONFLICT(owner,provider) DO NOTHING`, owner); err != nil {
			return res, 500, err
		}
		if err = tx.QueryRow(ctx, `SELECT id::text FROM connections WHERE owner=$1 AND provider='continuum'`, owner).Scan(&continuumConnID); err != nil {
			return res, 500, err
		}
	}

	for _, ent := range plannedEntities {
		if !ent.create {
			continue
		}
		if _, err = tx.Exec(ctx, `INSERT INTO entities(id,owner,kind,identifier,name) VALUES($1::uuid,$2::uuid,$3,$4,$5)`,
			ent.targetID, owner, ent.kind, strings.ToLower(strings.TrimSpace(ent.name)), ent.name); err != nil {
			return res, 500, err
		}
	}

	for _, ps := range plannedSources {
		if !ps.create {
			continue
		}
		src := ps.snap
		meta := map[string]any{
			"Restored":         true,
			"RestoredVersion":  1,
			"RestoredSourceID": src.ID,
			"RestoredProvider": src.Provider,
			"BodyOmitted":      true,
		}
		body := ""
		if src.FilePath != nil && *src.FilePath != "" {
			meta["FilePath"] = *src.FilePath
		}
		if src.FileSection != nil && *src.FileSection != "" {
			if sec, convErr := strconv.Atoi(*src.FileSection); convErr == nil {
				meta["FileSection"] = sec
			} else {
				meta["FileSection"] = *src.FileSection
			}
		}
		if src.Kind == "agent_handoff" {
			summary := ""
			if src.AgentSummary != nil {
				summary = strings.TrimSpace(*src.AgentSummary)
			}
			body = summary
			meta["Role"] = "assistant"
			meta["State"] = "agent_reported"
			meta["Handoff"] = map[string]any{"summary": summary}
		} else if src.Kind == "agent_decision" {
			summary := ""
			if src.AgentSummary != nil {
				summary = strings.TrimSpace(*src.AgentSummary)
			}
			body = summary
			meta["Role"] = "assistant"
			meta["State"] = "proposed"
			meta["Handoff"] = map[string]any{"summary": summary}
		}
		if links := noteLinkPathsBySource[src.ID]; len(links) > 0 {
			meta["FileNote"] = map[string]any{"links": links}
		}
		if targetIDs := noteLinkTargetsBySource[src.ID]; len(targetIDs) > 0 {
			meta["RestoredNoteLinks"] = targetIDs
		}

		occurredAt := time.Unix(0, 0).UTC()
		if src.OccurredAt != nil {
			occurredAt = src.OccurredAt.UTC()
			if src.Kind == "ai_conversation" || src.Kind == "ai_summary" {
				meta["Created"] = occurredAt.Format(time.RFC3339)
			}
		}
		metaBytes, err := json.Marshal(meta)
		if err != nil {
			return res, 500, err
		}
		contentHash := core.Digest([]byte("restore:" + ps.targetID + ":" + src.Kind + ":" + src.Title + ":" + body))
		if _, err = tx.Exec(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,$7,$8,$9,$10::jsonb,$11)`,
			ps.targetID, owner, continuumConnID, ps.remoteID, src.Kind, src.Title, body,
			"/?view=memory&source="+ps.targetID, occurredAt, metaBytes, contentHash); err != nil {
			return res, 500, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO source_events(owner,source,content_hash) VALUES($1::uuid,$2::uuid,$3)`,
			owner, ps.targetID, contentHash); err != nil {
			return res, 500, err
		}
	}

	// Pass 1: insert memories without replacement pointers.
	for _, pm := range plannedMemories {
		if !pm.create {
			continue
		}
		mem := pm.snap
		extractor := mem.Extractor
		if extractor == "" {
			extractor = "restore"
		}
		createdAt := time.Now().UTC()
		if mem.CreatedAt != nil {
			createdAt = mem.CreatedAt.UTC()
		}
		var factAt any
		if mem.FactAt != nil {
			factAt = mem.FactAt.UTC()
		}
		// Never silently promote proposed/agent_reported entries.
		decisionState := mem.DecisionState
		if mem.Resolution != nil && *mem.Resolution == "proposal" {
			decisionState = "proposal"
		}
		contentHash := core.Digest([]byte("restore-mem:" + pm.targetID + ":" + mem.Statement))
		if _, err = tx.Exec(ctx, `INSERT INTO memories(
 id,owner,source,category,statement,provenance,confidence,extractor,content_hash,created_at,
 fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
			pm.targetID, owner, pm.targetSource, mem.Category, mem.Statement, mem.Provenance, float32(*mem.Confidence),
			extractor, contentHash, createdAt, pm.factKey, mem.FactType, mem.FactTopic, pm.factProject, decisionState, factAt); err != nil {
			return res, 500, err
		}
	}

	// Pass 2: wire remapped replacement pointers on newly inserted memories only.
	for _, pm := range plannedMemories {
		if !pm.create || pm.snap.Replacement == nil || *pm.snap.Replacement == "" {
			continue
		}
		targetRepID := res.IDMap.Memories[*pm.snap.Replacement]
		if targetRepID == "" || targetRepID == pm.targetID {
			continue
		}
		if _, err = tx.Exec(ctx, `UPDATE memories SET superseded_by=$3::uuid WHERE owner=$1::uuid AND id=$2::uuid`,
			owner, pm.targetID, targetRepID); err != nil {
			return res, 500, err
		}
		if pm.snap.OwnerSuperseded && pm.snap.Resolution != nil && *pm.snap.Resolution == "superseded" && pm.snap.FactType == "decision" {
			if _, err = tx.Exec(ctx, `UPDATE memories m SET owner_superseded_by=kept.id
 FROM memories kept
 WHERE m.owner=$1::uuid AND m.id=$2::uuid
 AND kept.owner=$1::uuid AND kept.id=$3::uuid
 AND kept.invalidated_at IS NULL AND kept.owner_superseded_by IS NULL
 AND kept.fact_type='decision' AND kept.decision_state IN('approved','replacement')
 AND m.fact_type='decision' AND (kept.fact_project,kept.fact_topic)=(m.fact_project,m.fact_topic)`,
				owner, pm.targetID, targetRepID); err != nil {
				return res, 500, err
			}
		}
	}

	for _, rel := range plannedRels {
		if _, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4) ON CONFLICT DO NOTHING`,
			owner, rel.sourceID, rel.entityID, rel.relationship); err != nil {
			return res, 500, err
		}
	}

	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1::uuid,$2)`,
		owner, fmt.Sprintf("Restored project snapshot %s (%s)", projectTargetID, conflictMode)); err != nil {
		return res, 500, err
	}

	return res, 200, nil
}
