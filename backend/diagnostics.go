package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type subsystemHealth struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
}

type diagnosticsModels struct {
	Requests         int64 `json:"requests"`
	Tokens           int64 `json:"tokens"`
	ReservedCents    int64 `json:"reservedCents"`
	Failures         int64 `json:"failures"`
	AverageLatencyMs int64 `json:"averageLatencyMs"`
}

type diagnosticsJob struct {
	Kind      string     `json:"kind"`
	Attempts  int        `json:"attempts"`
	Active    bool       `json:"active"`
	LeaseAt   *time.Time `json:"lease_until,omitempty"`
	Available time.Time  `json:"available_at"`
	Error     string     `json:"error"`
	CreatedAt time.Time  `json:"created_at"`
	Provider  *string    `json:"provider,omitempty"`
}

type diagnosticsSyncConnection struct {
	Provider        string     `json:"provider"`
	Status          string     `json:"status"`
	SyncState       string     `json:"sync_state,omitempty"`
	LastSync        *time.Time `json:"last_sync,omitempty"`
	NextSync        *time.Time `json:"next_sync,omitempty"`
	SyncAgeSeconds  *int64     `json:"sync_age_seconds,omitempty"`
	InitialIndexing bool       `json:"initial_indexing"`
	NeedsReconnect  bool       `json:"needs_reconnect"`
	Error           string     `json:"error,omitempty"`
	SyncWarning     string     `json:"sync_warning,omitempty"`
}

type diagnosticsBackupReceipt struct {
	Status          string         `json:"status"`
	Summary         string         `json:"summary"`
	VerifiedAt      *time.Time     `json:"verified_at,omitempty"`
	Schema          string         `json:"schema,omitempty"`
	Revision        string         `json:"revision,omitempty"`
	SHA256          string         `json:"sha256,omitempty"`
	SizeBytes       int64          `json:"size_bytes,omitempty"`
	RestoreVerified bool           `json:"restore_verified"`
	AgeDays         *int           `json:"age_days,omitempty"`
	File            string         `json:"file,omitempty"`
	Counts          map[string]int `json:"counts,omitempty"`
	Error           string         `json:"error,omitempty"`
}

type diagnosticsSummary struct {
	Status         string                      `json:"status"`
	Revision       string                      `json:"revision"`
	BuildTime      string                      `json:"build_time,omitempty"`
	Schema         string                      `json:"schema"`
	Subsystems     []subsystemHealth           `json:"subsystems"`
	Models         diagnosticsModels           `json:"models"`
	Jobs           []diagnosticsJob            `json:"jobs"`
	Migrations     map[string]any              `json:"migrations"`
	Sync           map[string]any              `json:"sync"`
	Queues         map[string]any              `json:"queues"`
	Runner         map[string]any              `json:"runner"`
	ModelReadiness map[string]any              `json:"model_readiness"`
	Storage        map[string]any              `json:"storage"`
	Backup         diagnosticsBackupReceipt    `json:"backup"`
	ComputerUse    map[string]any              `json:"computer_use"`
	Connections    []diagnosticsSyncConnection `json:"-"`
}

var (
	diagBearerRE         = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	diagPrefixedRE       = regexp.MustCompile(`\b(?:sk|ghp|gho|ghu|ghs|ghr|github_pat|xai|ctm|ya29|AIza|cu)[A-Za-z0-9_-]{8,}`)
	diagQuerySecRE       = regexp.MustCompile(`(?i)([?&](?:token|access_token|refresh_token|code|key|api_key|secret|password|authorization|session|session_id|cookie)=)[^&\s"']+`)
	diagEnvSecRE         = regexp.MustCompile(`(?i)\b(CONTINUUM_KEY|POSTGRES_PASSWORD|CLOUD_MODEL_KEY|OPENAI_API_KEY|ANTHROPIC_API_KEY|XAI_API_KEY|GEMINI_API_KEY|GITHUB_CLIENT_SECRET|GOOGLE_CLIENT_SECRET|GMAIL_CLIENT_SECRET|CALENDAR_CLIENT_SECRET)\s*=\s*[^\s"']+`)
	diagLongTokRE        = regexp.MustCompile(`\b[A-Za-z0-9_-]{32,}\b`)
	diagEmailRE          = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	diagDataURIImgRE     = regexp.MustCompile(`(?i)data:image/[a-z0-9.+-]+;base64,[A-Za-z0-9+/=]{16,}`)
	diagCookieHdrRE      = regexp.MustCompile(`(?im)\b(cookie|set-cookie)\s*[:=]\s*[^\r\n]+`)
	diagAuthHdrRE        = regexp.MustCompile(`(?im)\b(authorization|x-api-key|x-auth-token)\s*[:=]\s*[^\r\n]+`)
	diagSecretFieldRE    = regexp.MustCompile(`(?i)\b(password|passwd|passcode|otp|mfa_code|pin|cvv|cvc|ssn|session_id|sessionid|cookie|secret|api_key|token)\s*[:=]\s*("[^"]*"|'[^']*'|[^\s,;]+)`)
)

func redactDiagnosticsText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = diagDataURIImgRE.ReplaceAllString(s, "[REDACTED_IMAGE]")
	s = diagCookieHdrRE.ReplaceAllString(s, "$1: [REDACTED]")
	s = diagAuthHdrRE.ReplaceAllString(s, "$1: [REDACTED]")
	s = diagSecretFieldRE.ReplaceAllString(s, "$1=[REDACTED]")
	s = diagBearerRE.ReplaceAllString(s, "$1 [REDACTED]")
	s = diagPrefixedRE.ReplaceAllString(s, "[REDACTED_TOKEN]")
	s = diagQuerySecRE.ReplaceAllString(s, "$1[REDACTED]")
	s = diagEnvSecRE.ReplaceAllString(s, "$1=[REDACTED]")
	s = diagEmailRE.ReplaceAllString(s, "[REDACTED_EMAIL]")
	s = diagLongTokRE.ReplaceAllStringFunc(s, func(tok string) string {
		if uuidRE.MatchString(tok) || strings.Contains(tok, "-") && len(tok) <= 36 {
			return tok
		}
		return "[REDACTED_SECRET]"
	})
	return truncate(s, 240)
}

func worstHealth(current, candidate string) string {
	rank := map[string]int{"ok": 0, "warning": 1, "error": 2}
	if rank[candidate] > rank[current] {
		return candidate
	}
	return current
}

func (a *app) expectedMigrationCount() (int, string) {
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return 0, ""
	}
	count, latest := 0, ""
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			count++
			if entry.Name() > latest {
				latest = entry.Name()
			}
		}
	}
	return count, latest
}

func inspectBackupStatus(currentSchema string) diagnosticsBackupReceipt {
	candidates := []string{}
	if configured := strings.TrimSpace(os.Getenv("CONTINUUM_BACKUP_STATUS")); configured != "" {
		candidates = append(candidates, configured)
	} else {
		candidates = append(candidates, "/backups/latest.json", filepath.Join(".continuum", "backups", "latest.json"))
	}
	var raw []byte
	var foundPath string
	for _, path := range candidates {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		b, readErr := readBounded(f, 32<<10)
		_ = f.Close()
		if readErr == nil {
			raw = b
			foundPath = path
			break
		}
	}
	if foundPath == "" {
		return diagnosticsBackupReceipt{
			Status:  "warning",
			Summary: "No verified backup recorded yet",
		}
	}
	var receipt struct {
		VerifiedAt      string         `json:"verified_at"`
		Schema          string         `json:"schema"`
		Revision        string         `json:"revision"`
		SHA256          string         `json:"sha256"`
		SizeBytes       int64          `json:"size_bytes"`
		RestoreVerified bool           `json:"restore_verified"`
		File            string         `json:"file"`
		Counts          map[string]int `json:"counts"`
		Error           string         `json:"error"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return diagnosticsBackupReceipt{
			Status:  "error",
			Summary: "Backup verification receipt is unreadable",
		}
	}
	out := diagnosticsBackupReceipt{
		Schema:          receipt.Schema,
		Revision:        receipt.Revision,
		SHA256:          receipt.SHA256,
		SizeBytes:       receipt.SizeBytes,
		RestoreVerified: receipt.RestoreVerified,
		File:            filepath.Base(strings.TrimSpace(receipt.File)),
		Counts:          receipt.Counts,
		Error:           redactDiagnosticsText(receipt.Error),
	}
	if out.File == "." || out.File == "/" {
		out.File = ""
	}
	if receipt.VerifiedAt != "" {
		if ts, err := time.Parse(time.RFC3339, receipt.VerifiedAt); err == nil {
			utc := ts.UTC()
			out.VerifiedAt = &utc
			days := max(0, int(time.Since(utc).Hours()/24))
			out.AgeDays = &days
		}
	}
	switch {
	case out.Error != "":
		out.Status = "error"
		out.Summary = "Last backup verification failed: " + out.Error
	case !out.RestoreVerified || out.VerifiedAt == nil || !sha256RE.MatchString(out.SHA256):
		out.Status = "warning"
		out.Summary = "Latest backup lacks a completed restore verification"
	case currentSchema != "" && out.Schema != "" && out.Schema != currentSchema:
		out.Status = "warning"
		out.Summary = fmt.Sprintf("Verified backup uses schema %s (current %s)", out.Schema, currentSchema)
	case out.AgeDays != nil && *out.AgeDays > 14:
		out.Status = "warning"
		out.Summary = fmt.Sprintf("Last verified backup is %d days old", *out.AgeDays)
	default:
		out.Status = "ok"
		if out.AgeDays != nil && *out.AgeDays == 0 {
			out.Summary = "Restore-verified today"
		} else if out.AgeDays != nil {
			out.Summary = fmt.Sprintf("Restore-verified %dd ago", *out.AgeDays)
		} else {
			out.Summary = "Restore-verified"
		}
	}
	return out
}

func (a *app) probeOllamaDiagnostics(ctx context.Context, modelName, embeddingModel string) (reachable bool, chatCount int, selectedReady bool, embeddingReady bool) {
	base := strings.TrimRight(env("OLLAMA_URL", "http://127.0.0.1:11434"), "/")
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, "GET", base+"/api/tags", nil)
	if err != nil {
		return false, 0, false, false
	}
	var list struct {
		Models []ollamaModelInfo `json:"models"`
	}
	if err := a.do(req, &list); err != nil {
		return false, 0, false, false
	}
	reachable = true
	wantEmbed := strings.TrimSpace(embeddingModel)
	if wantEmbed != "" && !strings.Contains(wantEmbed[strings.LastIndex(wantEmbed, "/")+1:], ":") {
		wantEmbed += ":latest"
	}
	for _, item := range list.Models {
		if isLocalChatCandidate(item.Name) {
			chatCount++
			if modelName != "" && (strings.EqualFold(item.Name, modelName) || strings.EqualFold(item.Name, modelName+":latest")) {
				selectedReady = true
			}
		}
		if wantEmbed != "" && (strings.EqualFold(item.Name, embeddingModel) || strings.EqualFold(item.Name, wantEmbed)) {
			embeddingReady = true
		}
	}
	if modelName == "" {
		selectedReady = chatCount > 0
	}
	return reachable, chatCount, selectedReady, embeddingReady
}

func (a *app) collectDiagnostics(ctx context.Context, owner string) (diagnosticsSummary, error) {
	out := diagnosticsSummary{
		Status:    "ok",
		Revision:  a.revision(),
		BuildTime: a.buildTimestamp(),
		Jobs:      []diagnosticsJob{},
	}

	// 1. Migrations
	var appliedCount int
	var latestSchema string
	if err := a.db.QueryRow(ctx, `SELECT count(*), coalesce(max(version),'') FROM schema_migrations`).Scan(&appliedCount, &latestSchema); err != nil {
		return diagnosticsSummary{}, err
	}
	expectedCount, expectedLatest := a.expectedMigrationCount()
	out.Schema = latestSchema
	migStatus, migSummary := "ok", fmt.Sprintf("Schema %s (%d/%d applied)", latestSchema, appliedCount, expectedCount)
	if expectedCount > 0 && (appliedCount < expectedCount || latestSchema == "") {
		migStatus = "error"
		migSummary = fmt.Sprintf("Pending migrations: %d/%d applied (expected %s)", appliedCount, expectedCount, expectedLatest)
	}
	out.Migrations = map[string]any{
		"applied":    appliedCount,
		"expected":   expectedCount,
		"latest":     latestSchema,
		"expected_latest": expectedLatest,
		"revision":   out.Revision,
		"build_time": out.BuildTime,
	}

	// 2. Models & settings readiness
	var models diagnosticsModels
	if err := a.db.QueryRow(ctx, `SELECT count(*),coalesce(sum(tokens),0),coalesce(sum(reserved_cents),0)::bigint,
 count(*) FILTER(WHERE failed),coalesce(round(avg(latency_ms)),0)::bigint
 FROM ai_usage WHERE owner=$1 AND created_at>=date_trunc('day',now(),'UTC')`, owner).
		Scan(&models.Requests, &models.Tokens, &models.ReservedCents, &models.Failures, &models.AverageLatencyMs); err != nil {
		return diagnosticsSummary{}, err
	}
	out.Models = models
	cfg, err := a.loadSettings(ctx, owner)
	if err != nil {
		return diagnosticsSummary{}, err
	}
	cloudConfigured := strings.TrimSpace(os.Getenv("CLOUD_MODEL_URL")) != "" &&
		strings.TrimSpace(os.Getenv("CLOUD_MODEL_NAME")) != "" &&
		strings.TrimSpace(os.Getenv("CLOUD_MODEL_KEY")) != ""
	var ollamaReachable, selectedReady, embeddingReady bool
	var chatModels int
	if cfg.Inference != "off" {
		ollamaReachable, chatModels, selectedReady, embeddingReady = a.probeOllamaDiagnostics(ctx, cfg.Model, cfg.EmbeddingModel)
	}
	modelStatus, modelSummary, modelDetail := "ok", "", ""
	switch cfg.Inference {
	case "off":
		modelSummary = "Inference disabled"
	case "cloud":
		if !cloudConfigured {
			modelStatus = "error"
			modelSummary = "Hosted inference selected, but cloud provider env is incomplete"
		} else if models.ReservedCents >= int64(cfg.DailyCents) && cfg.DailyCents > 0 {
			modelStatus = "warning"
			modelSummary = fmt.Sprintf("Daily cloud budget reached (%d¢/%d¢)", models.ReservedCents, cfg.DailyCents)
		} else {
			modelSummary = fmt.Sprintf("Hosted ready (%d¢/%d¢ used today)", models.ReservedCents, cfg.DailyCents)
		}
		if models.Failures > 0 && modelStatus == "ok" {
			modelStatus = "warning"
			modelSummary = fmt.Sprintf("%d model failures in %d requests today", models.Failures, models.Requests)
		}
	default:
		if !ollamaReachable {
			modelStatus = "error"
			modelSummary = "Local Ollama unreachable"
		} else if chatModels == 0 {
			modelStatus = "error"
			modelSummary = "No local Ollama chat models installed"
		} else if cfg.Model != "" && !selectedReady {
			modelStatus = "warning"
			modelSummary = fmt.Sprintf("Configured model %q not found in Ollama", cfg.Model)
		} else if cfg.EmbeddingModel != "" && !embeddingReady {
			modelStatus = "warning"
			modelSummary = fmt.Sprintf("Embedding model %q not installed in Ollama", cfg.EmbeddingModel)
		} else if models.Failures > 0 {
			modelStatus = "warning"
			modelSummary = fmt.Sprintf("%d failures in %d requests today", models.Failures, models.Requests)
		} else {
			modelSummary = fmt.Sprintf("%d local chat models ready", chatModels)
		}
	}
	if models.Requests > 0 {
		modelDetail = fmt.Sprintf("%d reqs · %d tokens · %d ms avg", models.Requests, models.Tokens, models.AverageLatencyMs)
	}
	out.ModelReadiness = map[string]any{
		"inference":             cfg.Inference,
		"model":                 cfg.Model,
		"embedding_model":       cfg.EmbeddingModel,
		"ollama_reachable":      ollamaReachable,
		"chat_models":           chatModels,
		"selected_model_ready":  selectedReady,
		"embedding_model_ready": embeddingReady,
		"cloud_configured":      cloudConfigured,
		"daily_cents":           cfg.DailyCents,
		"reserved_cents_today":  models.ReservedCents,
	}

	// 3. Jobs & queues
	jobRows, err := a.db.Query(ctx, `SELECT j.kind,j.attempts,j.active,j.lease_until,j.available_at,j.error,j.created_at,c.provider
 FROM jobs j LEFT JOIN connections c ON(j.owner,j.target)=(c.owner,c.id)
 WHERE j.owner=$1 AND (j.error<>'' OR j.active) ORDER BY j.created_at DESC LIMIT 30`, owner)
	if err != nil {
		return diagnosticsSummary{}, err
	}
	defer jobRows.Close()
	for jobRows.Next() {
		var j diagnosticsJob
		if scanErr := jobRows.Scan(&j.Kind, &j.Attempts, &j.Active, &j.LeaseAt, &j.Available, &j.Error, &j.CreatedAt, &j.Provider); scanErr != nil {
			return diagnosticsSummary{}, scanErr
		}
		j.Error = redactDiagnosticsText(j.Error)
		out.Jobs = append(out.Jobs, j)
	}
	if err := jobRows.Err(); err != nil {
		return diagnosticsSummary{}, err
	}
	var jobsActive, jobsRunning, jobsRetrying, jobsFailed int
	var oldestQueuedSec *int64
	if err := a.db.QueryRow(ctx, `SELECT
 count(*) FILTER(WHERE active),
 count(*) FILTER(WHERE active AND lease_until>now()),
 count(*) FILTER(WHERE active AND attempts>0 AND available_at>now()),
 count(*) FILTER(WHERE NOT active AND error<>''),
 greatest(0, extract(epoch from (now()-min(available_at) FILTER(WHERE active AND available_at<=now() AND (lease_until IS NULL OR lease_until<=now())))))::bigint
 FROM jobs WHERE owner=$1`, owner).Scan(&jobsActive, &jobsRunning, &jobsRetrying, &jobsFailed, &oldestQueuedSec); err != nil {
		return diagnosticsSummary{}, err
	}
	var runsApproval, runsQueued, runsExecuting, runsUncertain, runsFailed24h int
	if err := a.db.QueryRow(ctx, `SELECT
 count(*) FILTER(WHERE state='approval' AND execute_until>now()),
 count(*) FILTER(WHERE state='queued'),
 count(*) FILTER(WHERE state='executing'),
 count(*) FILTER(WHERE state='uncertain'),
 count(*) FILTER(WHERE state='failed' AND created_at>=now()-interval '24 hours')
 FROM runs WHERE owner=$1`, owner).Scan(&runsApproval, &runsQueued, &runsExecuting, &runsUncertain, &runsFailed24h); err != nil {
		return diagnosticsSummary{}, err
	}
	queueStatus, queueSummary := "ok", "Queues clear"
	switch {
	case jobsFailed > 0 || runsUncertain > 0 || (oldestQueuedSec != nil && *oldestQueuedSec > 600):
		queueStatus = "error"
		if jobsFailed > 0 {
			queueSummary = fmt.Sprintf("%d failed jobs require attention", jobsFailed)
		} else if runsUncertain > 0 {
			queueSummary = fmt.Sprintf("%d uncertain actions await reconciliation", runsUncertain)
		} else {
			queueSummary = fmt.Sprintf("Worker queue stalled (%ds oldest ready job)", *oldestQueuedSec)
		}
	case jobsRetrying > 0 || (oldestQueuedSec != nil && *oldestQueuedSec > 120):
		queueStatus = "warning"
		if jobsRetrying > 0 {
			queueSummary = fmt.Sprintf("%d jobs retrying", jobsRetrying)
		} else {
			queueSummary = fmt.Sprintf("Queue lag %ds", *oldestQueuedSec)
		}
	case jobsRunning > 0 || runsExecuting > 0 || jobsActive > 0:
		queueSummary = fmt.Sprintf("%d active jobs · %d executing runs", jobsActive, runsExecuting)
	}
	out.Queues = map[string]any{
		"jobs": map[string]any{
			"active":                    jobsActive,
			"running":                   jobsRunning,
			"retrying":                  jobsRetrying,
			"failed":                    jobsFailed,
			"oldest_queued_age_seconds": oldestQueuedSec,
		},
		"runs": map[string]any{
			"approval":   runsApproval,
			"queued":     runsQueued,
			"executing":  runsExecuting,
			"uncertain":  runsUncertain,
			"failed_24h": runsFailed24h,
		},
	}

	// 4. Sync age & connections
	connRows, err := a.db.Query(ctx, `SELECT c.provider,c.status,
 CASE WHEN c.status<>'connected' THEN ''
      WHEN j.lease_until>now() THEN 'syncing'
      WHEN j.available_at>now() THEN 'retrying'
      WHEN j.id IS NOT NULL OR c.next_sync<=now() THEN 'queued'
      ELSE 'scheduled' END,
 c.last_sync, c.next_sync,
 CASE WHEN c.last_sync IS NOT NULL THEN greatest(0, extract(epoch from (now()-c.last_sync))::bigint) END,
 c.last_sync IS NULL OR (c.provider='gmail' AND coalesce(c.cursor->>'backfillPage','')<>''),
 c.error='reconnect required' OR c.error LIKE 'provider returned HTTP 401%',
 c.error, coalesce(c.sync_warning,'')
 FROM connections c LEFT JOIN jobs j ON (j.owner,j.target)=(c.owner,c.id) AND j.kind='sync' AND j.active
 WHERE c.owner=$1 AND c.provider NOT IN('demo','chatgpt','claude','codex','claude-code','cursor','grok','antigravity','continuum')
 ORDER BY c.provider`, owner)
	if err != nil {
		return diagnosticsSummary{}, err
	}
	defer connRows.Close()
	conns := []diagnosticsSyncConnection{}
	staleThresholdSec := int64(max(cfg.SyncMinutes*3, 60) * 60)
	syncErrCount, syncWarnCount, syncConnected := 0, 0, 0
	var maxSyncAgeSec *int64
	for connRows.Next() {
		var item diagnosticsSyncConnection
		if scanErr := connRows.Scan(&item.Provider, &item.Status, &item.SyncState, &item.LastSync, &item.NextSync,
			&item.SyncAgeSeconds, &item.InitialIndexing, &item.NeedsReconnect, &item.Error, &item.SyncWarning); scanErr != nil {
			return diagnosticsSummary{}, scanErr
		}
		item.Error = redactDiagnosticsText(item.Error)
		item.SyncWarning = redactDiagnosticsText(item.SyncWarning)
		conns = append(conns, item)
		if item.Status == "connected" {
			syncConnected++
			if item.SyncAgeSeconds != nil && (maxSyncAgeSec == nil || *item.SyncAgeSeconds > *maxSyncAgeSec) {
				v := *item.SyncAgeSeconds
				maxSyncAgeSec = &v
			}
			if item.NeedsReconnect || item.Error != "" {
				syncErrCount++
			} else if item.SyncWarning != "" || item.InitialIndexing || (item.SyncAgeSeconds != nil && *item.SyncAgeSeconds > staleThresholdSec) {
				syncWarnCount++
			}
		}
	}
	if err := connRows.Err(); err != nil {
		return diagnosticsSummary{}, err
	}
	out.Connections = conns
	syncStatus, syncSummary := "ok", "No external sources connected"
	switch {
	case syncErrCount > 0:
		syncStatus = "error"
		syncSummary = fmt.Sprintf("%d connected source(s) blocked or require reconnect", syncErrCount)
	case syncWarnCount > 0:
		syncStatus = "warning"
		syncSummary = fmt.Sprintf("%d source(s) have stale sync or indexing warnings", syncWarnCount)
	case syncConnected > 0:
		if maxSyncAgeSec != nil {
			syncSummary = fmt.Sprintf("%d connected · oldest sync %dm ago", syncConnected, *maxSyncAgeSec/60)
		} else {
			syncSummary = fmt.Sprintf("%d connected", syncConnected)
		}
	}
	out.Sync = map[string]any{
		"connected":             syncConnected,
		"warning_count":         syncWarnCount,
		"error_count":           syncErrCount,
		"max_sync_age_seconds":  maxSyncAgeSec,
		"stale_threshold_seconds": staleThresholdSec,
		"connections":           conns,
	}

	// 5. Runner registry
	runnerEnabled := codingOwner(owner) && codingSpool() != ""
	registryPath := env("CODING_REGISTRY", filepath.Join(codingSpool(), "registry", "status.json"))
	var regPresent, regFresh bool
	var regUpdated *time.Time
	var regAgeSec *int64
	var regRepos, regProviders int
	if runnerEnabled {
		if f, err := os.Open(registryPath); err == nil {
			if b, readErr := readBounded(f, 32<<10); readErr == nil {
				var reg codingRegistry
				if json.Unmarshal(b, &reg) == nil && !reg.UpdatedAt.IsZero() {
					regPresent = true
					ts := reg.UpdatedAt.UTC()
					regUpdated = &ts
					age := max(0, int64(time.Since(ts).Seconds()))
					regAgeSec = &age
					regFresh = !reg.UpdatedAt.After(time.Now().Add(5*time.Second)) && time.Since(reg.UpdatedAt) <= 2*time.Minute
					regRepos = len(reg.Repositories)
					regProviders = len(reg.Providers)
				}
			}
			_ = f.Close()
		}
	}
	var activeCodingRuns int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM runs WHERE owner=$1 AND tool IN('coding.run','coding.apply') AND state IN('queued','executing')`, owner).Scan(&activeCodingRuns); err != nil {
		return diagnosticsSummary{}, err
	}
	_, codexErr := exec.LookPath("codex")
	_, claudeErr := exec.LookPath("claude")
	runnerStatus, runnerSummary := "ok", "Runner not configured for this account"
	if runnerEnabled {
		switch {
		case !regPresent && activeCodingRuns > 0:
			runnerStatus = "error"
			runnerSummary = "Coding runs waiting but runner heartbeat is missing"
		case !regPresent:
			runnerStatus = "warning"
			runnerSummary = "Runner heartbeat missing"
		case !regFresh && activeCodingRuns > 0:
			runnerStatus = "error"
			runnerSummary = fmt.Sprintf("Runner heartbeat stale (%ds ago) with active coding runs", *regAgeSec)
		case !regFresh:
			runnerStatus = "warning"
			runnerSummary = fmt.Sprintf("Runner heartbeat stale (%ds ago)", *regAgeSec)
		default:
			runnerSummary = fmt.Sprintf("Heartbeat fresh · %d repos · %d providers", regRepos, regProviders)
		}
	}
	out.Runner = map[string]any{
		"enabled":          runnerEnabled,
		"registry_present": regPresent,
		"fresh":            regFresh,
		"updated_at":       regUpdated,
		"age_seconds":      regAgeSec,
		"repositories":     regRepos,
		"providers":        regProviders,
		"active_runs":      activeCodingRuns,
		"codex_cli":        codexErr == nil,
		"claude_cli":       claudeErr == nil,
	}

	// 6. Storage
	var dbBytes int64
	var sourcesActive, sourcesSuppressed, memoriesCurrent, embeddingsCount, tasksCount, runsCount, threadsCount, turnsCount int
	if err := a.db.QueryRow(ctx, `SELECT
 pg_database_size(current_database()),
 (SELECT count(*) FROM sources WHERE owner=$1 AND NOT suppressed),
 (SELECT count(*) FROM sources WHERE owner=$1 AND suppressed),
 (SELECT count(*) FROM memories WHERE owner=$1 AND invalidated_at IS NULL),
 (SELECT count(*) FROM embeddings WHERE owner=$1),
 (SELECT count(*) FROM tasks WHERE owner=$1),
 (SELECT count(*) FROM runs WHERE owner=$1),
 (SELECT count(*) FROM assistant_threads WHERE owner=$1),
 (SELECT count(*) FROM home_turns WHERE owner=$1)`, owner).
		Scan(&dbBytes, &sourcesActive, &sourcesSuppressed, &memoriesCurrent, &embeddingsCount, &tasksCount, &runsCount, &threadsCount, &turnsCount); err != nil {
		return diagnosticsSummary{}, err
	}
	diskFree, diskTotal := inspectDiskStorage()
	storageStatus, storageSummary := "ok", fmt.Sprintf("DB %.1f MiB · %d active sources", float64(dbBytes)/(1024*1024), sourcesActive)
	if diskFree > 0 && diskFree < 256<<20 {
		storageStatus = "error"
		storageSummary = fmt.Sprintf("Critically low disk free space (%.0f MiB)", float64(diskFree)/(1024*1024))
	} else if diskFree > 0 && diskTotal > 0 && (diskFree < 2<<30 || (diskFree < 5<<30 && (diskFree*100)/diskTotal < 5)) {
		storageStatus = "warning"
		storageSummary = fmt.Sprintf("Low disk free space (%.2f GiB free)", float64(diskFree)/(1024*1024*1024))
	} else if sourcesActive > 0 && cfg.EmbeddingModel != "" && embeddingsCount == 0 {
		storageStatus = "warning"
		storageSummary = "Embedding model set, 0 source embeddings built"
	}
	out.Storage = map[string]any{
		"database_bytes":     dbBytes,
		"disk_free_bytes":    diskFree,
		"disk_total_bytes":   diskTotal,
		"sources_active":     sourcesActive,
		"sources_suppressed": sourcesSuppressed,
		"memories_current":   memoriesCurrent,
		"embeddings":         embeddingsCount,
		"tasks":              tasksCount,
		"runs":               runsCount,
		"threads":            threadsCount,
		"turns":              turnsCount,
	}

	// 7. Backup
	backup := inspectBackupStatus(latestSchema)
	out.Backup = backup

	if cuPolicy, cuErr := a.loadComputerUsePolicyTx(ctx, a.db, owner); cuErr == nil {
		out.ComputerUse = map[string]any{
			"gated":             true,
			"runtime_available": cuPolicy.RuntimeAvailable,
			"browser_enabled":   cuPolicy.BrowserEnabled,
			"desktop_enabled":   cuPolicy.DesktopEnabled,
			"allow_writes":      cuPolicy.AllowWrites,
			"emergency_stop":    cuPolicy.EmergencyStop,
			"isolated_profile":  cuPolicy.IsolatedProfile,
			"credential_mode":   cuPolicy.CredentialMode,
			"paired_hosts":      cuPolicy.PairedHosts,
			"policy_version":    cuPolicy.PolicyVersion,
		}
	}

	out.Subsystems = []subsystemHealth{
		{ID: "migrations", Name: "Migrations", Status: migStatus, Summary: migSummary},
		{ID: "sync", Name: "Sync age", Status: syncStatus, Summary: syncSummary},
		{ID: "queues", Name: "Queues", Status: queueStatus, Summary: queueSummary},
		{ID: "runner", Name: "Runner registry", Status: runnerStatus, Summary: runnerSummary},
		{ID: "models", Name: "Model readiness", Status: modelStatus, Summary: modelSummary, Detail: modelDetail},
		{ID: "storage", Name: "Storage", Status: storageStatus, Summary: storageSummary},
		{ID: "backup", Name: "Last verified backup", Status: backup.Status, Summary: backup.Summary},
	}
	for _, sub := range out.Subsystems {
		out.Status = worstHealth(out.Status, sub.Status)
	}
	return out, nil
}

func (a *app) diagnostics(w http.ResponseWriter, r *http.Request) {
	summary, err := a.collectDiagnostics(r.Context(), uid(r))
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, summary)
}

func (a *app) diagnosticsBundle(w http.ResponseWriter, r *http.Request) {
	ctx, owner := r.Context(), uid(r)
	summary, err := a.collectDiagnostics(ctx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	cfg, err := a.loadSettings(ctx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	auditRows, err := a.db.Query(ctx, `SELECT id,event,created_at FROM audit WHERE owner=$1 ORDER BY id DESC LIMIT 50`, owner)
	if err != nil {
		internal(w, err)
		return
	}
	defer auditRows.Close()
	auditEntries := []map[string]any{}
	for auditRows.Next() {
		var id int64
		var event string
		var createdAt time.Time
		if scanErr := auditRows.Scan(&id, &event, &createdAt); scanErr != nil {
			internal(w, scanErr)
			return
		}
		auditEntries = append(auditEntries, map[string]any{
			"id":         id,
			"event":      redactDiagnosticsText(event),
			"created_at": createdAt,
		})
	}
	if err := auditRows.Err(); err != nil {
		internal(w, err)
		return
	}
	runRows, err := a.db.Query(ctx, `SELECT id,tool,state,created_at,coalesce(outcome->>'error','') FROM runs
 WHERE owner=$1 ORDER BY created_at DESC LIMIT 20`, owner)
	if err != nil {
		internal(w, err)
		return
	}
	defer runRows.Close()
	recentRuns := []map[string]any{}
	for runRows.Next() {
		var id, tool, state, runErr string
		var createdAt time.Time
		if scanErr := runRows.Scan(&id, &tool, &state, &createdAt, &runErr); scanErr != nil {
			internal(w, scanErr)
			return
		}
		entry := map[string]any{"id": id, "tool": tool, "state": state, "created_at": createdAt}
		if clean := redactDiagnosticsText(runErr); clean != "" {
			entry["error"] = clean
		}
		recentRuns = append(recentRuns, entry)
	}
	if err := runRows.Err(); err != nil {
		internal(w, err)
		return
	}
	now := time.Now().UTC()
	bundle := map[string]any{
		"generated_at":    now.Format(time.RFC3339),
		"revision":        summary.Revision,
		"build_time":      summary.BuildTime,
		"schema":          summary.Schema,
		"status":          summary.Status,
		"subsystems":      summary.Subsystems,
		"migrations":      summary.Migrations,
		"sync":            summary.Sync,
		"queues":          summary.Queues,
		"runner":          summary.Runner,
		"model_readiness": summary.ModelReadiness,
		"storage":         summary.Storage,
		"backup":          summary.Backup,
		"computer_use":    summary.ComputerUse,
		"models":          summary.Models,
		"jobs":            summary.Jobs,
		"recent_runs":     recentRuns,
		"audit":           auditEntries,
		"settings": map[string]any{
			"timezone":        cfg.Timezone,
			"inference":       cfg.Inference,
			"model":           cfg.Model,
			"embeddingModel":  cfg.EmbeddingModel,
			"retentionDays":   cfg.RetentionDays,
			"syncMinutes":     cfg.SyncMinutes,
			"dailyCents":      cfg.DailyCents,
			"codingProvider":  cfg.CodingProvider,
			"codingMinutes":   cfg.CodingMinutes,
			"approvalPolicy":  cfg.ApprovalPolicy,
			"cloudConfigured": summary.ModelReadiness["cloud_configured"],
		},
		"redactions": []string{
			"credentials",
			"oauth_tokens",
			"bearer_tokens",
			"passwords",
			"encryption_keys",
			"source_bodies",
			"memory_statements",
			"prompts_and_payloads",
			"emails",
			"cookies",
			"screenshots",
		},
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="continuum-diagnostics-%s.json"`, now.Format("20060102T150405Z")))
	encode(w, 200, bundle)
}

func (a *app) sourceDetail(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT to_jsonb(s)-'owner'-'connection'-'remote_id'-'search'-'suppressed'||
 jsonb_build_object('conversation_id',(SELECT e.conversation FROM import_evidence e WHERE (e.owner,e.source)=(s.owner,s.id)
 ORDER BY e.conversation LIMIT 1),'projects',coalesce((SELECT jsonb_agg(DISTINCT p.name ORDER BY p.name) FROM source_entities x JOIN entities p
 ON (p.owner,p.id)=(x.owner,x.entity) WHERE (x.owner,x.source)=(s.owner,s.id) AND ` + activeRelationship + ` AND p.kind IN('repository','project')),'[]'))
 FROM sources s
 WHERE s.owner=$1 AND s.id=$2 AND NOT s.suppressed`, uid(r), sqlID(r))
}
