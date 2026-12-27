package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/memory"

	"github.com/jackc/pgx/v5"
)

var (
	errRemoteModelBlocked    = core.ErrRemoteModelBlocked
	errModelMissing          = core.ErrModelMissing
	errOllamaEndpointBlocked = core.ErrOllamaEndpointBlocked
)

type ollamaModelInfo struct {
	Name         string   `json:"name"`
	Model        string   `json:"model,omitempty"`
	Size         int64    `json:"size"`
	Digest       string   `json:"digest,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	RemoteHost   string   `json:"remote_host,omitempty"`
	RemoteModel  string   `json:"remote_model,omitempty"`
	Details      struct {
		ParameterSize     string `json:"parameter_size"`
		Family            string `json:"family"`
		QuantizationLevel string `json:"quantization_level"`
		ContextLength     int    `json:"context_length,omitempty"`
		EmbeddingLength   int    `json:"embedding_length,omitempty"`
	} `json:"details"`
}

func isRemoteOllamaName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return lower == "" || strings.Contains(lower, ":cloud") || strings.HasSuffix(lower, "-cloud")
}

func isLocalOllamaModelInfo(m ollamaModelInfo) bool {
	return !isRemoteOllamaName(m.Name) && strings.TrimSpace(m.RemoteHost) == "" && strings.TrimSpace(m.RemoteModel) == ""
}

func normalizeOllamaModelName(model string) string {
	name := strings.TrimSpace(model)
	if name == "" {
		return ""
	}
	last := name[strings.LastIndex(name, "/")+1:]
	if !strings.Contains(last, ":") {
		name += ":latest"
	}
	return name
}

func ollamaModelMatches(candidate, configured string) bool {
	c := strings.TrimSpace(candidate)
	w := strings.TrimSpace(configured)
	if c == "" || w == "" {
		return false
	}
	if strings.EqualFold(c, w) {
		return true
	}
	return strings.EqualFold(normalizeOllamaModelName(c), normalizeOllamaModelName(w))
}

func hasOllamaCapability(m ollamaModelInfo, want string) bool {
	for _, capName := range m.Capabilities {
		if strings.EqualFold(strings.TrimSpace(capName), want) {
			return true
		}
	}
	return false
}

func localOllamaBaseURL() (string, error) {
	base, err := url.Parse(strings.TrimSpace(env("OLLAMA_URL", "http://127.0.0.1:11434")))
	if err != nil || base.Hostname() == "" || base.User != nil || (base.Scheme != "http" && base.Scheme != "https") {
		return "", errOllamaEndpointBlocked
	}
	host := strings.ToLower(base.Hostname())
	if host != "localhost" && host != "127.0.0.1" && host != "::1" && host != "host.docker.internal" && host != "ollama" {
		return "", errOllamaEndpointBlocked
	}
	return strings.TrimRight(base.String(), "/"), nil
}

func availableOllamaMemoryBudget() int64 {
	if raw := strings.TrimSpace(os.Getenv("OLLAMA_MAX_MODEL_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	var availableKB, totalKB int64
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemAvailable:":
			availableKB, _ = strconv.ParseInt(fields[1], 10, 64)
		case "MemTotal:":
			totalKB, _ = strconv.ParseInt(fields[1], 10, 64)
		}
	}
	kb := availableKB
	if kb <= 0 {
		kb = totalKB
	}
	if kb <= 0 {
		return 0
	}
	// Reserve ~35% of available host RAM for OS/PostgreSQL/KV-cache overhead.
	return (kb * 1024 * 65) / 100
}

func isLocalEmbeddingCandidate(name string) bool {
	if isRemoteOllamaName(name) {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, embed := range []string{"embed", "minilm", "bge-", "nomic", "mxbai", "e5-", "gte-", "paraphrase"} {
		if strings.Contains(lower, embed) {
			return true
		}
	}
	return false
}

func isLocalChatCandidate(name string) bool {
	if isRemoteOllamaName(name) {
		return false
	}
	return !isLocalEmbeddingCandidate(name)
}

func isLocalChatModelInfo(m ollamaModelInfo) bool {
	if !isLocalOllamaModelInfo(m) {
		return false
	}
	if len(m.Capabilities) > 0 {
		return hasOllamaCapability(m, "completion")
	}
	return isLocalChatCandidate(m.Name)
}

func isLocalEmbeddingModelInfo(m ollamaModelInfo) bool {
	if !isLocalOllamaModelInfo(m) {
		return false
	}
	if len(m.Capabilities) > 0 {
		return hasOllamaCapability(m, "embedding") && !hasOllamaCapability(m, "completion")
	}
	return isLocalEmbeddingCandidate(m.Name)
}

func chooseLocalChatModelForHardware(models []ollamaModelInfo, maxBytes int64) string {
	var fitPlain, fitAny, allPlain, allAny []ollamaModelInfo
	for _, m := range models {
		if !isLocalChatModelInfo(m) {
			continue
		}
		lower := strings.ToLower(m.Name)
		isVL := strings.Contains(lower, "vl")
		allAny = append(allAny, m)
		if !isVL {
			allPlain = append(allPlain, m)
		}
		if maxBytes <= 0 || m.Size <= 0 || m.Size <= maxBytes {
			fitAny = append(fitAny, m)
			if !isVL {
				fitPlain = append(fitPlain, m)
			}
		}
	}
	pick := func(pool []ollamaModelInfo) string {
		if len(pool) == 0 {
			return ""
		}
		for _, preferred := range []string{"qwen3:4b", "qwen3:8b", "qwen2.5:7b", "qwen2.5:3b", "llama3.1:8b", "gemma3:4b", "llama3.2:3b", "mistral:7b"} {
			for _, m := range pool {
				if strings.EqualFold(m.Name, preferred) {
					return m.Name
				}
			}
		}
		return pool[0].Name
	}
	for _, pool := range [][]ollamaModelInfo{fitPlain, fitAny} {
		if selected := pick(pool); selected != "" {
			return selected
		}
	}
	// If every installed model exceeds the soft budget, pick the smallest chat model instead of failing blindly.
	for _, pool := range [][]ollamaModelInfo{allPlain, allAny} {
		if len(pool) == 0 {
			continue
		}
		smallest := pool[0]
		for _, m := range pool[1:] {
			if m.Size > 0 && (smallest.Size <= 0 || m.Size < smallest.Size) {
				smallest = m
			}
		}
		return smallest.Name
	}
	return ""
}

func chooseLocalChatModel(names []string) string {
	models := make([]ollamaModelInfo, 0, len(names))
	for _, name := range names {
		models = append(models, ollamaModelInfo{Name: name})
	}
	return chooseLocalChatModelForHardware(models, 0)
}

func (a *app) fetchOllamaTags(ctx context.Context) ([]ollamaModelInfo, error) {
	base, err := localOllamaBaseURL()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Models []ollamaModelInfo `json:"models"`
	}
	if err = a.do(req, &list); err != nil {
		return nil, err
	}
	return list.Models, nil
}

func (a *app) localInstalledChatModels(ctx context.Context) ([]ollamaModelInfo, error) {
	models, err := a.fetchOllamaTags(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ollamaModelInfo, 0, len(models))
	for _, item := range models {
		if isLocalChatModelInfo(item) {
			out = append(out, item)
		}
	}
	return out, nil
}

func (a *app) localChatModel(ctx context.Context) (string, error) {
	models, err := a.localInstalledChatModels(ctx)
	if err != nil {
		return "", err
	}
	if model := chooseLocalChatModelForHardware(models, availableOllamaMemoryBudget()); model != "" {
		return model, nil
	}
	return "", errors.New("Local Ollama is not available to prepare this review")
}

func (a *app) localModel(ctx context.Context, model string) error {
	// Ollama can proxy cloud-only model names through a local server.
	if strings.TrimSpace(model) == "" {
		return fmt.Errorf("%w: Local model unavailable", errModelMissing)
	}
	if isRemoteOllamaName(model) {
		return fmt.Errorf("%w: Local model unavailable", errRemoteModelBlocked)
	}
	base, err := localOllamaBaseURL()
	if err != nil {
		return err
	}
	var result struct {
		RemoteHost  string `json:"remote_host"`
		RemoteModel string `json:"remote_model"`
	}
	err = a.modelRequest(ctx, base+"/api/show", "", map[string]string{"model": model}, &result)
	if err != nil {
		var up upstreamError
		if errors.As(err, &up) && up.status == http.StatusNotFound {
			return fmt.Errorf("%w: Local model unavailable", errModelMissing)
		}
		return errors.New("Local model unavailable")
	}
	if result.RemoteHost != "" || result.RemoteModel != "" {
		return fmt.Errorf("%w: Local model unavailable", errRemoteModelBlocked)
	}
	return nil
}

func (a *app) localModelIdentityWithDim(ctx context.Context, model string) (string, int, error) {
	if err := a.localModel(ctx, model); err != nil {
		return "", 0, err
	}
	models, err := a.fetchOllamaTags(ctx)
	if err != nil {
		return "", 0, err
	}
	name := normalizeOllamaModelName(model)
	for _, item := range models {
		if !ollamaModelMatches(item.Name, name) {
			continue
		}
		if !isLocalOllamaModelInfo(item) {
			return "", 0, fmt.Errorf("%w: local embedding model blocked", errRemoteModelBlocked)
		}
		if len(item.Digest) >= 32 && len(item.Digest) <= 120 {
			return "ollama:" + normalizeOllamaModelName(item.Name) + "@" + item.Digest, item.Details.EmbeddingLength, nil
		}
	}
	return "", 0, fmt.Errorf("%w: local embedding model missing", errModelMissing)
}

func (a *app) localModelIdentity(ctx context.Context, model string) (string, error) {
	id, _, err := a.localModelIdentityWithDim(ctx, model)
	return id, err
}

func validateEmbeddingVector(vec []float32) bool {
	if len(vec) == 0 || len(vec) > 4096 {
		return false
	}
	for _, val := range vec {
		if math.IsNaN(float64(val)) || math.IsInf(float64(val), 0) {
			return false
		}
	}
	return true
}

func (a *app) embedding(ctx context.Context, model, text string) ([]float32, error) {
	if isRemoteOllamaName(model) {
		return nil, fmt.Errorf("%w: remote embedding blocked", errRemoteModelBlocked)
	}
	base, err := localOllamaBaseURL()
	if err != nil {
		return nil, err
	}
	var result struct{ Embeddings [][]float32 }
	err = a.modelRequest(ctx, base+"/api/embed", "", map[string]any{"model": model, "input": truncate(text, 6000), "truncate": true}, &result)
	if err != nil || len(result.Embeddings) != 1 || !validateEmbeddingVector(result.Embeddings[0]) {
		return nil, errors.New("embedding unavailable")
	}
	return result.Embeddings[0], nil
}

// embeddings requests a batched Ollama /api/embed call when len(texts) > 1 and falls
// back to per-item calls if the endpoint only returns a single embedding.
func (a *app) embeddings(ctx context.Context, model string, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if len(texts) == 1 {
		vec, err := a.embedding(ctx, model, texts[0])
		if err != nil {
			return nil, err
		}
		return [][]float32{vec}, nil
	}
	if isRemoteOllamaName(model) {
		return nil, fmt.Errorf("%w: remote embedding blocked", errRemoteModelBlocked)
	}
	base, err := localOllamaBaseURL()
	if err != nil {
		return nil, err
	}
	inputs := make([]string, len(texts))
	for i, text := range texts {
		inputs[i] = truncate(text, 6000)
	}
	var result struct{ Embeddings [][]float32 }
	err = a.modelRequest(ctx, base+"/api/embed", "", map[string]any{"model": model, "input": inputs, "truncate": true}, &result)
	if err == nil && len(result.Embeddings) == len(texts) {
		valid := true
		for _, vec := range result.Embeddings {
			if !validateEmbeddingVector(vec) {
				valid = false
				break
			}
		}
		if valid {
			return result.Embeddings, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		vec, singleErr := a.embedding(ctx, model, text)
		if singleErr != nil {
			return nil, singleErr
		}
		out[i] = vec
	}
	return out, nil
}

func (a *app) modelRequest(ctx context.Context, url, key string, payload any, out any) error {
	return requestModel(ctx, a.client, url, key, payload, out)
}

func requestModel(ctx context.Context, client *http.Client, url, key string, payload any, out any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return requestModelJSON(ctx, client, url, key, raw, out)
}

func requestModelJSON(ctx context.Context, client *http.Client, url, key string, raw []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return requestJSON(client, req, out)
}

var continueEmbedding = memory.ContinueEmbedding

func embeddableConnectionPredicate(filesOwnerParam string) string {
	return memory.EmbeddableConnectionPredicate(filesOwnerParam)
}

func embeddableSourceContentPredicate() string {
	return memory.EmbeddableSourceContentPredicate()
}

func embeddableSourcePredicate(filesOwnerParam string) string {
	return memory.EmbeddableSourcePredicate(filesOwnerParam)
}

func enqueueConnectionEmbedJobTx(ctx context.Context, tx pgx.Tx, owner, connID string) error {
	return memory.EnqueueConnectionEmbedJobTx(ctx, tx, owner, connID)
}

func enqueueEmbedJobsTx(ctx context.Context, tx pgx.Tx, owner string) error {
	return memory.EnqueueEmbedJobsTx(ctx, tx, owner)
}

func (a *app) embedConnection(ctx context.Context, j job) error {
	return a.mem().EmbedConnection(ctx, j.owner, j.target)
}

func (a *app) rebuildEmbeddings(ctx context.Context, owner, conn, model string) error {
	return a.mem().RebuildEmbeddings(ctx, owner, conn, model)
}

type discoveredModel struct {
	Name              string `json:"name"`
	Digest            string `json:"digest,omitempty"`
	SizeBytes         int64  `json:"sizeBytes,omitempty"`
	ParameterSize     string `json:"parameterSize,omitempty"`
	Family            string `json:"family,omitempty"`
	QuantizationLevel string `json:"quantizationLevel,omitempty"`
	ContextLength     int    `json:"contextLength,omitempty"`
	EmbeddingLength   int    `json:"embeddingLength,omitempty"`
	FitsMemoryBudget  bool   `json:"fitsMemoryBudget"`
	Recommended       bool   `json:"recommended,omitempty"`
}

type storedEmbeddingGroup struct {
	Model      string `json:"model"`
	Dimensions int    `json:"dimensions"`
	Count      int    `json:"count"`
}

type modelSelectionStatus struct {
	Configured string `json:"configured"`
	Effective  string `json:"effective"`
	Status     string `json:"status"`
	Message    string `json:"message"`
}

type embeddingLifecycleStatus struct {
	Configured        string                 `json:"configured"`
	Identity          string                 `json:"identity"`
	Status            string                 `json:"status"`
	Dimension         int                    `json:"dimension"`
	TotalSources      int                    `json:"totalSources"`
	IndexedSources    int                    `json:"indexedSources"`
	PendingSources    int                    `json:"pendingSources"`
	MismatchedSources int                    `json:"mismatchedSources"`
	Percent           int                    `json:"percent"`
	ActiveJobs        int                    `json:"activeJobs"`
	FailedJobs        int                    `json:"failedJobs"`
	LastError         string                 `json:"lastError,omitempty"`
	StoredGroups      []storedEmbeddingGroup `json:"storedGroups"`
	Message           string                 `json:"message"`
}

type modelLifecycle struct {
	OllamaReachable   bool                     `json:"ollamaReachable"`
	OllamaError       string                   `json:"ollamaError,omitempty"`
	OllamaEndpoint    string                   `json:"ollamaEndpoint"`
	MemoryBudgetBytes int64                    `json:"memoryBudgetBytes"`
	RecommendedModel  string                   `json:"recommendedModel"`
	ChatModels        []discoveredModel        `json:"chatModels"`
	EmbeddingModels   []discoveredModel        `json:"embeddingModels"`
	SelectedModel     modelSelectionStatus     `json:"selectedModel"`
	Embedding         embeddingLifecycleStatus `json:"embedding"`
}

func (a *app) collectModelLifecycle(ctx context.Context, owner string, cfg settings) (modelLifecycle, error) {
	budget := availableOllamaMemoryBudget()
	out := modelLifecycle{
		MemoryBudgetBytes: budget,
		ChatModels:        []discoveredModel{},
		EmbeddingModels:   []discoveredModel{},
		SelectedModel:     modelSelectionStatus{Configured: cfg.Model},
		Embedding:         embeddingLifecycleStatus{Configured: cfg.EmbeddingModel, StoredGroups: []storedEmbeddingGroup{}},
	}
	base, baseErr := localOllamaBaseURL()
	if baseErr != nil {
		out.OllamaEndpoint = "(blocked non-local endpoint)"
		out.OllamaError = baseErr.Error()
	} else {
		out.OllamaEndpoint = base
	}

	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var tags []ollamaModelInfo
	if baseErr == nil {
		fetched, err := a.fetchOllamaTags(probeCtx)
		if err != nil {
			out.OllamaError = "Local Ollama is unreachable"
		} else {
			out.OllamaReachable = true
			tags = fetched
		}
	}

	var chatPool []ollamaModelInfo
	for _, m := range tags {
		if isLocalChatModelInfo(m) {
			chatPool = append(chatPool, m)
		}
	}
	recommended := chooseLocalChatModelForHardware(chatPool, budget)
	out.RecommendedModel = recommended

	toDiscovered := func(m ollamaModelInfo, rec bool) discoveredModel {
		fits := budget <= 0 || m.Size <= 0 || m.Size <= budget
		return discoveredModel{
			Name:              m.Name,
			Digest:            m.Digest,
			SizeBytes:         m.Size,
			ParameterSize:     m.Details.ParameterSize,
			Family:            m.Details.Family,
			QuantizationLevel: m.Details.QuantizationLevel,
			ContextLength:     m.Details.ContextLength,
			EmbeddingLength:   m.Details.EmbeddingLength,
			FitsMemoryBudget:  fits,
			Recommended:       rec,
		}
	}
	for _, m := range tags {
		if isLocalChatModelInfo(m) {
			out.ChatModels = append(out.ChatModels, toDiscovered(m, recommended != "" && strings.EqualFold(m.Name, recommended)))
		} else if isLocalEmbeddingModelInfo(m) {
			out.EmbeddingModels = append(out.EmbeddingModels, toDiscovered(m, false))
		}
	}

	// Reasoning model selection status.
	switch cfg.Inference {
	case "off":
		out.SelectedModel.Status = "off"
		out.SelectedModel.Message = "Reasoning inference is off. Workspace search uses keyword/embedding retrieval."
	case "cloud":
		out.SelectedModel.Status = "cloud"
		out.SelectedModel.Effective = cfg.Model
		out.SelectedModel.Message = "Hosted inference is enabled with per-request disclosure approval."
	default:
		switch {
		case cfg.Model != "" && isRemoteOllamaName(cfg.Model):
			out.SelectedModel.Status = "remote_blocked"
			out.SelectedModel.Message = fmt.Sprintf("Cloud-proxied model %q is blocked for local inference.", cfg.Model)
		case baseErr != nil:
			out.SelectedModel.Status = "unreachable"
			out.SelectedModel.Message = baseErr.Error()
		case !out.OllamaReachable:
			out.SelectedModel.Status = "unreachable"
			out.SelectedModel.Message = "Local Ollama is unreachable. Deterministic lookup and keyword search stay active."
		case cfg.Model == "":
			if recommended != "" {
				out.SelectedModel.Status = "auto"
				out.SelectedModel.Effective = recommended
				out.SelectedModel.Message = fmt.Sprintf("Auto-selected %s for your available memory.", recommended)
			} else {
				out.SelectedModel.Status = "missing"
				out.SelectedModel.Message = "No local Ollama chat models installed."
			}
		default:
			var matched string
			for _, m := range out.ChatModels {
				if ollamaModelMatches(m.Name, cfg.Model) {
					matched = m.Name
					break
				}
			}
			if matched == "" {
				out.SelectedModel.Status = "missing"
				out.SelectedModel.Message = fmt.Sprintf("Configured model %q is not installed in local Ollama.", cfg.Model)
			} else if err := a.localModel(probeCtx, cfg.Model); err != nil {
				if errors.Is(err, errRemoteModelBlocked) {
					out.SelectedModel.Status = "remote_blocked"
					out.SelectedModel.Message = fmt.Sprintf("Model %q proxies to a remote host and is blocked.", cfg.Model)
				} else {
					out.SelectedModel.Status = "missing"
					out.SelectedModel.Message = fmt.Sprintf("Configured model %q could not be verified in local Ollama.", cfg.Model)
				}
			} else {
				out.SelectedModel.Status = "ready"
				out.SelectedModel.Effective = matched
				out.SelectedModel.Message = fmt.Sprintf("Ready (%s).", matched)
			}
		}
	}

	// Stored embeddings & reindex progress.
	ownerIsFiles := filesOwner(owner)
	totalQuery := `SELECT count(*) FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.owner=$1 AND ` + embeddableSourcePredicate("$2")
	if err := a.db.QueryRow(ctx, totalQuery, owner, ownerIsFiles).Scan(&out.Embedding.TotalSources); err != nil {
		return modelLifecycle{}, err
	}
	storedGroupsQuery := `SELECT e.model, e.dimensions, count(*)
 FROM embeddings e
 JOIN sources s ON (s.owner,s.id)=(e.owner,e.source)
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE e.owner=$1 AND ` + embeddableSourcePredicate("$2") + `
 GROUP BY e.model, e.dimensions
 ORDER BY count(*) DESC, e.model, e.dimensions`
	groupRows, err := a.db.Query(ctx, storedGroupsQuery, owner, ownerIsFiles)
	if err != nil {
		return modelLifecycle{}, err
	}
	defer groupRows.Close()
	for groupRows.Next() {
		var g storedEmbeddingGroup
		if err := groupRows.Scan(&g.Model, &g.Dimensions, &g.Count); err != nil {
			return modelLifecycle{}, err
		}
		out.Embedding.StoredGroups = append(out.Embedding.StoredGroups, g)
	}
	if err := groupRows.Err(); err != nil {
		return modelLifecycle{}, err
	}

	var lastErr string
	jobsQuery := `WITH latest AS MATERIALIZED (
 SELECT DISTINCT ON (j.target) j.active, j.error, j.created_at
 FROM jobs j
 JOIN connections c ON (c.owner,c.id)=(j.owner,j.target)
 WHERE j.owner=$1 AND j.kind='embed' AND ` + embeddableConnectionPredicate("$2") + `
   AND EXISTS(SELECT 1 FROM sources s WHERE (s.owner,s.connection)=(c.owner,c.id) AND ` + embeddableSourceContentPredicate() + `)
 ORDER BY j.target, j.active DESC, j.created_at DESC
)
SELECT
 count(*) FILTER(WHERE active),
 count(*) FILTER(WHERE NOT active AND error<>''),
 coalesce((array_agg(error ORDER BY active DESC, created_at DESC) FILTER(WHERE error<>''))[1],'')
FROM latest`
	if err := a.db.QueryRow(ctx, jobsQuery, owner, ownerIsFiles).
		Scan(&out.Embedding.ActiveJobs, &out.Embedding.FailedJobs, &lastErr); err != nil {
		return modelLifecycle{}, err
	}
	if lastErr != "" {
		out.Embedding.LastError = truncate(lastErr, 200)
	}

	wantEmbed := strings.TrimSpace(cfg.EmbeddingModel)
	switch {
	case wantEmbed == "":
		out.Embedding.Status = "none"
		out.Embedding.FailedJobs = 0
		out.Embedding.LastError = ""
		out.Embedding.Message = "No embedding model configured. Memory retrieval uses keyword (BM25) search."
	case isRemoteOllamaName(wantEmbed):
		out.Embedding.Status = "remote_blocked"
		out.Embedding.Message = fmt.Sprintf("Remote embedding model %q is blocked. Keyword retrieval remains active.", wantEmbed)
	case baseErr != nil:
		out.Embedding.Status = "unreachable"
		out.Embedding.Message = baseErr.Error()
	case !out.OllamaReachable:
		out.Embedding.Status = "unreachable"
		out.Embedding.Message = "Local Ollama is unreachable. Keyword retrieval remains active."
	default:
		var matchedTag *ollamaModelInfo
		normWant := normalizeOllamaModelName(wantEmbed)
		for i := range tags {
			if ollamaModelMatches(tags[i].Name, normWant) {
				matchedTag = &tags[i]
				break
			}
		}
		if matchedTag == nil {
			out.Embedding.Status = "missing"
			out.Embedding.Message = fmt.Sprintf("Embedding model %q is not installed in local Ollama. Keyword retrieval remains active.", wantEmbed)
			break
		}
		if !isLocalOllamaModelInfo(*matchedTag) {
			out.Embedding.Status = "remote_blocked"
			out.Embedding.Message = fmt.Sprintf("Embedding model %q proxies to a remote host and is blocked.", wantEmbed)
			break
		}
		if err := a.localModel(probeCtx, wantEmbed); err != nil {
			if errors.Is(err, errRemoteModelBlocked) {
				out.Embedding.Status = "remote_blocked"
				out.Embedding.Message = fmt.Sprintf("Embedding model %q proxies to a remote host and is blocked.", wantEmbed)
			} else {
				out.Embedding.Status = "missing"
				out.Embedding.Message = fmt.Sprintf("Embedding model %q is unavailable in local Ollama. Keyword retrieval remains active.", wantEmbed)
			}
			break
		}
		if len(matchedTag.Digest) < 32 || len(matchedTag.Digest) > 120 {
			out.Embedding.Status = "missing"
			out.Embedding.Message = fmt.Sprintf("Embedding model %q has no verifiable local digest.", wantEmbed)
			break
		}
		identity := "ollama:" + normalizeOllamaModelName(matchedTag.Name) + "@" + matchedTag.Digest
		dim := matchedTag.Details.EmbeddingLength
		out.Embedding.Identity = identity
		if dim == 0 {
			var dimsForID []int
			for _, g := range out.Embedding.StoredGroups {
				if g.Model == identity && !slices.Contains(dimsForID, g.Dimensions) {
					dimsForID = append(dimsForID, g.Dimensions)
				}
			}
			if len(dimsForID) == 1 {
				dim = dimsForID[0]
			}
		}
		out.Embedding.Dimension = dim

		var indexed, mismatched int
		indexedQuery := `SELECT
 count(e.source) FILTER(WHERE $3=0 OR e.dimensions=$3),
 count(e.source) FILTER(WHERE $3>0 AND e.dimensions<>$3)
 FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN embeddings e ON (e.owner,e.source,e.content_hash,e.model)=(s.owner,s.id,s.content_hash,$2)
 WHERE s.owner=$1 AND ` + embeddableSourcePredicate("$4")
		if err := a.db.QueryRow(ctx, indexedQuery, owner, identity, dim, ownerIsFiles).Scan(&indexed, &mismatched); err != nil {
			return modelLifecycle{}, err
		}
		out.Embedding.IndexedSources = indexed
		out.Embedding.MismatchedSources = mismatched
		if out.Embedding.TotalSources > indexed {
			out.Embedding.PendingSources = out.Embedding.TotalSources - indexed
		}
		if out.Embedding.TotalSources == 0 {
			out.Embedding.Percent = 100
		} else {
			out.Embedding.Percent = min(100, (indexed*100)/out.Embedding.TotalSources)
		}

		var otherDimMismatch bool
		if dim > 0 {
			for _, g := range out.Embedding.StoredGroups {
				if g.Model != identity && g.Dimensions != dim {
					otherDimMismatch = true
					break
				}
			}
		}

		switch {
		case mismatched > 0:
			out.Embedding.Status = "dimension_mismatch"
			out.Embedding.Message = fmt.Sprintf("%d stored vectors for %s do not match %d dims. Keyword retrieval continues until reindexed.", mismatched, wantEmbed, dim)
		case out.Embedding.ActiveJobs > 0 && out.Embedding.PendingSources > 0:
			out.Embedding.Status = "rebuilding"
			if otherDimMismatch {
				out.Embedding.Message = fmt.Sprintf("Rebuilding %d-dim vectors (%d/%d sources indexed). Prior incompatible dimensions are isolated; keyword retrieval remains active.", dim, indexed, out.Embedding.TotalSources)
			} else {
				out.Embedding.Message = fmt.Sprintf("Rebuilding embeddings (%d/%d sources indexed). Keyword retrieval remains active.", indexed, out.Embedding.TotalSources)
			}
		case out.Embedding.ActiveJobs > 0:
			out.Embedding.Status = "rebuilding"
			out.Embedding.Message = fmt.Sprintf("Finalizing embedding index (%d/%d sources indexed).", indexed, out.Embedding.TotalSources)
		case out.Embedding.FailedJobs > 0 && out.Embedding.PendingSources > 0:
			out.Embedding.Status = "partial"
			out.Embedding.Message = fmt.Sprintf("Embedding job stopped with %d/%d sources pending. Keyword retrieval remains active.", out.Embedding.PendingSources, out.Embedding.TotalSources)
		case out.Embedding.PendingSources > 0:
			if otherDimMismatch && indexed == 0 {
				out.Embedding.Status = "dimension_mismatch"
				out.Embedding.Message = fmt.Sprintf("Stored vectors use another dimension than %s (%d dims). Rebuild embeddings; keyword retrieval remains active.", wantEmbed, dim)
			} else {
				out.Embedding.Status = "partial"
				out.Embedding.Message = fmt.Sprintf("%d of %d sources indexed (%d%%). Keyword retrieval covers unindexed sources.", indexed, out.Embedding.TotalSources, out.Embedding.Percent)
			}
		default:
			out.Embedding.Status = "ready"
			out.Embedding.FailedJobs = 0
			out.Embedding.LastError = ""
			if dim > 0 {
				out.Embedding.Message = fmt.Sprintf("Ready (%d-dim vectors, %d/%d sources indexed).", dim, indexed, out.Embedding.TotalSources)
			} else {
				out.Embedding.Message = fmt.Sprintf("Ready (%d/%d sources indexed).", indexed, out.Embedding.TotalSources)
			}
		}
	}

	return out, nil
}
