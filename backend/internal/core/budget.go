package core

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	UsageKindInference = "inference"
	UsageKindCoding    = "coding"
	UsageKindExtract   = "extract"

	ReservationActive     = "active"
	ReservationReleased   = "released"
	ReservationReconciled = "reconciled"

	QuotaStatusUnknown = "unknown"
	QuotaStatusKnown   = "known"

	BudgetWindowHours = 24

	// DefaultCodingReserveCents is the minimal per-run cloud-cost allowance reserved while a coding run is active
	// when dailyCents is enabled, bounded by the remaining headroom.
	DefaultCodingReserveCents = 1
	// DefaultCodingReserveTokens is the per-run token allowance reserved while a coding run is active
	// when dailyTokens is enabled, bounded by the remaining headroom.
	DefaultCodingReserveTokens = 1000
	// DefaultInferenceReserveTokens is the default per-call token allowance reserved by ReserveAIUsage
	// when dailyTokens is enabled and a caller does not supply an explicit ceiling.
	DefaultInferenceReserveTokens = 1000
)

// TokenAccountingMode specifies whether input_tokens already includes cached input tokens.
type TokenAccountingMode string

const (
	// TokenModeInclusive matches OpenAI/Codex/Grok reporting where input_tokens includes cached_tokens.
	TokenModeInclusive TokenAccountingMode = "inclusive"
	// TokenModeExclusive matches Anthropic/Claude reporting where input_tokens excludes cache_read and cache_creation tokens.
	TokenModeExclusive TokenAccountingMode = "exclusive"
)

var (
	ErrDailyCentsExceeded        = errors.New("Daily cloud budget reached. Wait for the rolling 24-hour window to reset or increase dailyCents in Settings.")
	ErrDailyTokensExceeded       = errors.New("Daily token budget reached. Wait for the rolling 24-hour window to reset or increase dailyTokens in Settings.")
	ErrCodingConcurrencyExceeded = errors.New("Maximum concurrent coding runs reached. Wait for an active run to finish or increase maxConcurrentCoding in Settings.")
)

// TokenUsage captures normalized, non-negative, cache-aware token accounting without double-counting cached input.
type TokenUsage struct {
	Mode                TokenAccountingMode `json:"mode"`
	InputTokens         int                 `json:"inputTokens"`
	OutputTokens        int                 `json:"outputTokens"`
	CachedInputTokens   int                 `json:"cachedInputTokens"`
	CacheCreationTokens int                 `json:"cacheCreationTokens"`
	UncachedInputTokens int                 `json:"uncachedInputTokens"`
	BillableTokens      int                 `json:"billableTokens"`
	TotalTokens         int                 `json:"totalTokens"`
}

// ComputeTokenUsage normalizes token counts without double-counting cached input tokens.
//   - TokenModeInclusive (OpenAI/Codex/Grok style): input includes cachedInput, so
//     uncached = max(0, input - cachedInput) and billable = uncached + cacheCreation + output.
//   - TokenModeExclusive (Anthropic/Claude style): input excludes cachedInput and cacheCreation, so
//     uncached = input and billable = input + cacheCreation + output.
func ComputeTokenUsage(mode TokenAccountingMode, input, output, cachedInput, cacheCreation int) TokenUsage {
	input = max(0, input)
	output = max(0, output)
	cachedInput = max(0, cachedInput)
	cacheCreation = max(0, cacheCreation)

	var uncached, billable, total int
	if mode == TokenModeExclusive {
		uncached = input
		billable = input + cacheCreation + output
		total = input + cachedInput + cacheCreation + output
	} else {
		mode = TokenModeInclusive
		uncached = max(0, input-cachedInput)
		billable = uncached + cacheCreation + output
		total = max(input, cachedInput) + cacheCreation + output
	}
	return TokenUsage{
		Mode:                mode,
		InputTokens:         input,
		OutputTokens:        output,
		CachedInputTokens:   cachedInput,
		CacheCreationTokens: cacheCreation,
		UncachedInputTokens: uncached,
		BillableTokens:      billable,
		TotalTokens:         total,
	}
}

// TokenModeForProvider maps a provider or coding agent name to its cache-token reporting convention.
func TokenModeForProvider(provider string) TokenAccountingMode {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude", "claude-code", "anthropic":
		return TokenModeExclusive
	default:
		return TokenModeInclusive
	}
}

// QuotaInfo explicitly distinguishes an unknown provider quota from a known numeric balance.
type QuotaInfo struct {
	Status    string `json:"status"`
	Remaining *int64 `json:"remaining"`
}

// ClassifyQuota returns QuotaStatusUnknown when remaining is nil, and QuotaStatusKnown otherwise.
func ClassifyQuota(remaining *int64) QuotaInfo {
	if remaining == nil {
		return QuotaInfo{Status: QuotaStatusUnknown, Remaining: nil}
	}
	v := max(int64(0), *remaining)
	return QuotaInfo{Status: QuotaStatusKnown, Remaining: &v}
}

// HasKnownQuota reports whether a verifiable numeric quota balance is present.
func HasKnownQuota(remaining *int64) bool {
	return remaining != nil
}

// IsQuotaExhausted reports whether a known quota balance is zero or negative.
// Unknown (nil) quota is never treated as exhausted or available.
func IsQuotaExhausted(remaining *int64) bool {
	return remaining != nil && *remaining <= 0
}

// TokenBreakdown aggregates rolling 24h token counts for one usage kind.
type TokenBreakdown struct {
	Requests            int64 `json:"requests"`
	ReservedCents       int64 `json:"reservedCents"`
	InputTokens         int64 `json:"inputTokens"`
	OutputTokens        int64 `json:"outputTokens"`
	CachedInputTokens   int64 `json:"cachedInputTokens"`
	CacheCreationTokens int64 `json:"cacheCreationTokens"`
	BillableTokens      int64 `json:"billableTokens"`
	TotalTokens         int64 `json:"totalTokens"`
}

// BudgetWindow summarizes an owner's unified rolling 24-hour inference + coding resource usage and limits.
type BudgetWindow struct {
	WindowHours         int                       `json:"windowHours"`
	CloudCentsUsed      int64                     `json:"cloudCentsUsed"`
	CloudCentsLimit     int                       `json:"cloudCentsLimit"`
	ReservedCentsActive int64                     `json:"reservedCentsActive"`
	TokensUsed          int64                     `json:"tokensUsed"`
	DailyTokensLimit    int                       `json:"dailyTokensLimit"`
	InputTokens         int64                     `json:"inputTokens"`
	OutputTokens        int64                     `json:"outputTokens"`
	CachedInputTokens   int64                     `json:"cachedInputTokens"`
	CacheCreationTokens int64                     `json:"cacheCreationTokens"`
	BillableTokens      int64                     `json:"billableTokens"`
	ReservedTokensAct   int64                     `json:"reservedTokensActive"`
	ActiveCodingRuns    int                       `json:"activeCodingRuns"`
	MaxConcurrentCoding int                       `json:"maxConcurrentCoding"`
	QuotaStatus         string                    `json:"quotaStatus"`
	QuotaRemaining      *int64                    `json:"quotaRemaining"`
	ProviderQuotas      map[string]QuotaInfo      `json:"providerQuotas,omitempty"`
	ByKind              map[string]TokenBreakdown `json:"byKind"`
}

type sqlExecutor interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

type sqlQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// LockOwnerBudget acquires a transaction-scoped advisory lock serializing budget and concurrency checks per owner.
// Call after LockOwner whenever both locks are needed so lock ordering stays strictly deterministic.
func LockOwnerBudget(ctx context.Context, tx pgx.Tx, owner string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('continuum:budget:' || $1, 0))`, owner)
	return err
}

// ReleaseExpiredBudgetReservations transitions expired active reservations to released so stuck slots self-heal.
func ReleaseExpiredBudgetReservations(ctx context.Context, tx pgx.Tx, owner string) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE budget_reservations
 SET status='released', reconciled_at=clock_timestamp()
 WHERE owner=$1 AND status='active' AND expires_at<=clock_timestamp()`, owner)
	return tag.RowsAffected(), err
}

// ReserveAIUsage atomically checks rolling 24h cloud-cents and optional daily-token windows under the owner budget lock
// and inserts an unreconciled ai_usage reservation row. Local calls (reserveCents == 0) bypass dailyCents.
func ReserveAIUsage(ctx context.Context, tx pgx.Tx, owner, kind, model string, reserveCents, reserveTokens, dailyCents, dailyTokens int, runID string) (int64, error) {
	if kind != UsageKindInference && kind != UsageKindCoding && kind != UsageKindExtract {
		kind = UsageKindInference
	}
	if err := LockOwnerBudget(ctx, tx, owner); err != nil {
		return 0, err
	}
	if _, err := ReleaseExpiredBudgetReservations(ctx, tx, owner); err != nil {
		return 0, err
	}
	var centsUsed, activeCents, tokensUsed, activeTokens int64
	err := tx.QueryRow(ctx, `SELECT
 coalesce((SELECT sum(reserved_cents) FROM ai_usage WHERE owner=$1 AND created_at>=now()-interval '24 hours'),0)::bigint,
 coalesce((SELECT sum(reserved_cents) FROM budget_reservations WHERE owner=$1 AND status='active'),0)::bigint,
 coalesce((SELECT sum(CASE WHEN reconciled_at IS NOT NULL OR billable_tokens>0 THEN billable_tokens ELSE tokens END) FROM ai_usage WHERE owner=$1 AND created_at>=now()-interval '24 hours'),0)::bigint,
 coalesce((SELECT sum(reserved_tokens) FROM budget_reservations WHERE owner=$1 AND status='active'),0)::bigint`,
		owner).Scan(&centsUsed, &activeCents, &tokensUsed, &activeTokens)
	if err != nil {
		return 0, err
	}
	if reserveCents > 0 && centsUsed+activeCents+int64(reserveCents) > int64(dailyCents) {
		return 0, ErrDailyCentsExceeded
	}
	reservedTok := max(0, reserveTokens)
	if dailyTokens > 0 {
		remaining := int64(dailyTokens) - (tokensUsed + activeTokens)
		if remaining <= 0 {
			return 0, ErrDailyTokensExceeded
		}
		if reservedTok <= 0 {
			reservedTok = int(min(int64(DefaultInferenceReserveTokens), remaining))
		} else if int64(reservedTok) > remaining {
			return 0, ErrDailyTokensExceeded
		}
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO ai_usage(owner,kind,model,tokens,billable_tokens,reserved_cents,run_id)
 VALUES($1,$2,$3,$4,$4,$5::numeric,nullif($6,'')::uuid) RETURNING id`,
		owner, kind, model, reservedTok, max(0, reserveCents), runID).Scan(&id)
	return id, err
}

// ReconcileAIUsage reconciles an ai_usage row exactly once (guarded by reconciled_at IS NULL).
// Repeated calls return (false, nil) without modifying usage or double-charging.
func ReconcileAIUsage(ctx context.Context, exec sqlExecutor, owner string, id int64, usage TokenUsage, latencyMS int64, attempted, failed bool) (bool, error) {
	total := usage.TotalTokens
	if total == 0 && usage.BillableTokens > 0 {
		total = usage.BillableTokens
	}
	tag, err := exec.Exec(ctx, `UPDATE ai_usage SET
 tokens=$3,
 input_tokens=$4,
 output_tokens=$5,
 cached_input_tokens=$6,
 cache_creation_tokens=$7,
 billable_tokens=$8,
 latency_ms=$9,
 failed=$10,
 reserved_cents=CASE WHEN $11 THEN reserved_cents ELSE 0 END,
 reconciled_at=clock_timestamp()
 WHERE owner=$1 AND id=$2 AND reconciled_at IS NULL`,
		owner, id, max(0, total), max(0, usage.InputTokens), max(0, usage.OutputTokens),
		max(0, usage.CachedInputTokens), max(0, usage.CacheCreationTokens), max(0, usage.BillableTokens),
		int(max(int64(0), latencyMS)), failed, attempted)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ReserveCodingBudget atomically enforces maxConcurrentCoding, optional dailyTokens, and optional dailyCents
// under the owner budget lock. Re-entering for the same active runID is idempotent and returns the existing reservation ID.
func ReserveCodingBudget(ctx context.Context, tx pgx.Tx, owner, runID string, maxConcurrent, dailyTokens int, expiresAt time.Time, dailyCents ...int) (string, error) {
	if !UUIDRE.MatchString(runID) {
		return "", errors.New("invalid coding run ID for budget reservation")
	}
	if err := LockOwnerBudget(ctx, tx, owner); err != nil {
		return "", err
	}
	if _, err := ReleaseExpiredBudgetReservations(ctx, tx, owner); err != nil {
		return "", err
	}
	var existing string
	err := tx.QueryRow(ctx, `SELECT id::text FROM budget_reservations
 WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid AND status='active'`, owner, runID).Scan(&existing)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if maxConcurrent > 0 {
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM budget_reservations
 WHERE owner=$1 AND kind='coding' AND status='active'`, owner).Scan(&active); err != nil {
			return "", err
		}
		if active >= maxConcurrent {
			return "", ErrCodingConcurrencyExceeded
		}
	}
	hasDailyCents := len(dailyCents) > 0
	centsLimit := 0
	if hasDailyCents {
		centsLimit = dailyCents[0]
		if centsLimit <= 0 {
			return "", ErrDailyCentsExceeded
		}
	}
	var reserveCents, reserveTokens int64
	if dailyTokens > 0 || centsLimit > 0 {
		var centsUsed, activeCents, tokensUsed, activeTokens int64
		if err := tx.QueryRow(ctx, `SELECT
 coalesce((SELECT sum(reserved_cents) FROM ai_usage WHERE owner=$1 AND created_at>=now()-interval '24 hours'),0)::bigint,
 coalesce((SELECT sum(reserved_cents) FROM budget_reservations WHERE owner=$1 AND status='active'),0)::bigint,
 coalesce((SELECT sum(CASE WHEN reconciled_at IS NOT NULL OR billable_tokens>0 THEN billable_tokens ELSE tokens END) FROM ai_usage WHERE owner=$1 AND created_at>=now()-interval '24 hours'),0)::bigint,
 coalesce((SELECT sum(reserved_tokens) FROM budget_reservations WHERE owner=$1 AND status='active'),0)::bigint`, owner).Scan(&centsUsed, &activeCents, &tokensUsed, &activeTokens); err != nil {
			return "", err
		}
		if centsLimit > 0 {
			remainingCents := int64(centsLimit) - (centsUsed + activeCents)
			if remainingCents <= 0 {
				return "", ErrDailyCentsExceeded
			}
			reserveCents = min(int64(DefaultCodingReserveCents), remainingCents)
		}
		if dailyTokens > 0 {
			remaining := int64(dailyTokens) - (tokensUsed + activeTokens)
			if remaining <= 0 {
				return "", ErrDailyTokensExceeded
			}
			reserveTokens = min(int64(DefaultCodingReserveTokens), remaining)
		}
	}
	if expiresAt.IsZero() {
		expiresAt = time.Now().Add(15 * time.Minute)
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO budget_reservations(owner,kind,run_id,reserved_cents,reserved_tokens,status,expires_at)
 VALUES($1,'coding',$2::uuid,$5,$4,'active',$3) RETURNING id::text`, owner, runID, expiresAt, reserveTokens, reserveCents).Scan(&id)
	return id, err
}

// ExtractOutcomeUsage parses runner outcome usage fields using the provider's cache-accounting convention.
func ExtractOutcomeUsage(provider string, outcome map[string]any) (usage TokenUsage, cents int64, latencyMS int64, hasUsage bool) {
	usage, cents, _, latencyMS, hasUsage = ExtractOutcomeUsageWithCost(provider, outcome)
	return usage, cents, latencyMS, hasUsage
}

// ExtractOutcomeUsageWithCost behaves like ExtractOutcomeUsage and additionally reports whether costUSD
// was explicitly present (distinguishing an explicit $0 from omitted/unknown pricing).
func ExtractOutcomeUsageWithCost(provider string, outcome map[string]any) (usage TokenUsage, cents int64, hasCost bool, latencyMS int64, hasUsage bool) {
	if len(outcome) == 0 {
		return TokenUsage{}, 0, false, 0, false
	}
	if elapsed, ok := asNonNegInt(outcome["elapsedMs"]); ok {
		latencyMS = int64(elapsed)
	}
	rawUsage, ok := outcome["usage"].(map[string]any)
	if !ok || len(rawUsage) == 0 {
		return TokenUsage{}, 0, false, latencyMS, false
	}
	inTok, hasIn := asNonNegInt(rawUsage["inputTokens"])
	outTok, hasOut := asNonNegInt(rawUsage["outputTokens"])
	cachedTok, hasCached := asNonNegInt(rawUsage["cachedInputTokens"])
	cacheCreateTok, hasCreate := asNonNegInt(rawUsage["cacheCreationTokens"])
	thinkingTok, hasThinking := asNonNegInt(rawUsage["thinkingTokens"])
	totalTok, hasTotal := asNonNegInt(rawUsage["totalTokens"])
	if costUSD, ok := asNonNegFloat(rawUsage["costUSD"]); ok {
		if costUSD > 0 {
			cents = int64(math.Ceil(costUSD*100 - 1e-9))
			if cents < 1 {
				cents = 1
			}
		} else {
			cents = 0
		}
		hasCost = true
		hasUsage = true
	}
	if hasIn || hasOut || hasCached || hasCreate || hasThinking {
		mode := TokenModeForProvider(provider)
		if mode == TokenModeExclusive && !hasCreate && hasTotal && totalTok > inTok+cachedTok+outTok {
			cacheCreateTok = totalTok - (inTok + cachedTok + outTok)
		}
		usage = ComputeTokenUsage(mode, inTok, outTok, cachedTok, cacheCreateTok)
		if thinkingTok > 0 {
			usage.BillableTokens += thinkingTok
			usage.TotalTokens += thinkingTok
		}
		if mode != TokenModeExclusive && hasTotal && totalTok > usage.TotalTokens {
			excess := totalTok - usage.TotalTokens
			usage.BillableTokens += excess
			usage.TotalTokens += excess
		}
		hasUsage = true
		return usage, cents, hasCost, latencyMS, hasUsage
	}
	if hasTotal {
		usage = TokenUsage{
			Mode:           TokenModeForProvider(provider),
			BillableTokens: totalTok,
			TotalTokens:    totalTok,
		}
		hasUsage = true
	}
	return usage, cents, hasCost, latencyMS, hasUsage
}

func asNonNegInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		if n >= 0 {
			return n, true
		}
	case int64:
		if n >= 0 {
			return int(n), true
		}
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 {
			return int(math.Round(n)), true
		}
	}
	return 0, false
}

func asNonNegFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 {
			return n, true
		}
	case int:
		if n >= 0 {
			return float64(n), true
		}
	case int64:
		if n >= 0 {
			return float64(n), true
		}
	}
	return 0, false
}

// ReconcileCodingBudget atomically transitions a coding run's active reservation to reconciled/released
// and records its cache-aware ai_usage row at most once. When costUSD is omitted from the receipt,
// the reservation's reserved_cents allowance is retained instead of resetting cost to zero.
func ReconcileCodingBudget(ctx context.Context, tx pgx.Tx, owner, runID, model, provider string, outcome map[string]any, failed bool) (bool, error) {
	return reconcileCodingBudget(ctx, tx, owner, runID, model, provider, outcome, failed, false)
}

// RecordUncertainCodingUsage records captured partial usage for an unconfirmed coding stop
// while keeping its budget_reservations row active so the concurrency slot and reserved cost
// allowance stay held until termination is confirmed or the reservation expires.
func RecordUncertainCodingUsage(ctx context.Context, tx pgx.Tx, owner, runID, model, provider string, outcome map[string]any) (bool, error) {
	return reconcileCodingBudget(ctx, tx, owner, runID, model, provider, outcome, true, true)
}

func reconcileCodingBudget(ctx context.Context, tx pgx.Tx, owner, runID, model, provider string, outcome map[string]any, failed, keepActive bool) (bool, error) {
	if !UUIDRE.MatchString(runID) {
		return false, nil
	}
	if err := LockOwnerBudget(ctx, tx, owner); err != nil {
		return false, err
	}
	usage, cents, hasCost, latencyMS, hasUsage := ExtractOutcomeUsageWithCost(provider, outcome)
	if keepActive {
		if !hasUsage {
			return false, nil
		}
		effectiveCents := int64(0)
		if hasCost {
			effectiveCents = max(int64(0), cents)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO ai_usage(
 owner,kind,model,tokens,input_tokens,output_tokens,cached_input_tokens,cache_creation_tokens,billable_tokens,
 reserved_cents,latency_ms,failed,reconciled_at,run_id)
 VALUES($1,'coding',$2,$3,$4,$5,$6,$7,$8,$9::numeric,$10,$11,NULL,$12::uuid)
 ON CONFLICT (owner, kind, run_id) WHERE run_id IS NOT NULL DO NOTHING`,
			owner, model, max(0, usage.TotalTokens), max(0, usage.InputTokens), max(0, usage.OutputTokens),
			max(0, usage.CachedInputTokens), max(0, usage.CacheCreationTokens), max(0, usage.BillableTokens),
			effectiveCents, int(max(int64(0), latencyMS)), failed, runID)
		if err != nil {
			return false, err
		}
		return tag.RowsAffected() == 1, nil
	}
	nextStatus := ReservationReleased
	if hasUsage {
		nextStatus = ReservationReconciled
	}
	var reservedCents int64
	transitioned := false
	err := tx.QueryRow(ctx, `UPDATE budget_reservations
 SET status=$3, reconciled_at=clock_timestamp()
 WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid AND status='active' AND reconciled_at IS NULL
 RETURNING reserved_cents::bigint`,
		owner, runID, nextStatus).Scan(&reservedCents)
	if err == nil {
		transitioned = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if !transitioned {
		// Already reconciled/released (or no reservation existed): check if usage already recorded.
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ai_usage WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid)`, owner, runID).Scan(&exists); err != nil {
			return false, err
		}
		if exists || !hasUsage {
			return false, nil
		}
	}
	if !hasUsage {
		return transitioned, nil
	}
	effectiveCents := max(int64(0), cents)
	if !hasCost {
		effectiveCents = max(int64(0), reservedCents)
	}
	query := `INSERT INTO ai_usage(
 owner,kind,model,tokens,input_tokens,output_tokens,cached_input_tokens,cache_creation_tokens,billable_tokens,
 reserved_cents,latency_ms,failed,reconciled_at,run_id)
 VALUES($1,'coding',$2,$3,$4,$5,$6,$7,$8,$9::numeric,$10,$11,clock_timestamp(),$12::uuid)
 ON CONFLICT (owner, kind, run_id) WHERE run_id IS NOT NULL DO NOTHING`
	if transitioned {
		query = `INSERT INTO ai_usage(
 owner,kind,model,tokens,input_tokens,output_tokens,cached_input_tokens,cache_creation_tokens,billable_tokens,
 reserved_cents,latency_ms,failed,reconciled_at,run_id)
 VALUES($1,'coding',$2,$3,$4,$5,$6,$7,$8,$9::numeric,$10,$11,clock_timestamp(),$12::uuid)
 ON CONFLICT (owner, kind, run_id) WHERE run_id IS NOT NULL DO UPDATE SET
  model=EXCLUDED.model,
  tokens=EXCLUDED.tokens,
  input_tokens=EXCLUDED.input_tokens,
  output_tokens=EXCLUDED.output_tokens,
  cached_input_tokens=EXCLUDED.cached_input_tokens,
  cache_creation_tokens=EXCLUDED.cache_creation_tokens,
  billable_tokens=EXCLUDED.billable_tokens,
  reserved_cents=EXCLUDED.reserved_cents,
  latency_ms=EXCLUDED.latency_ms,
  failed=EXCLUDED.failed,
  reconciled_at=EXCLUDED.reconciled_at`
	}
	_, err = tx.Exec(ctx, query,
		owner, model, max(0, usage.TotalTokens), max(0, usage.InputTokens), max(0, usage.OutputTokens),
		max(0, usage.CachedInputTokens), max(0, usage.CacheCreationTokens), max(0, usage.BillableTokens),
		effectiveCents, int(max(int64(0), latencyMS)), failed, runID)
	if err != nil {
		return false, err
	}
	return true, nil
}

// ReleaseCodingBudget releases an active coding reservation without recording usage.
func ReleaseCodingBudget(ctx context.Context, tx pgx.Tx, owner, runID string) (bool, error) {
	if !UUIDRE.MatchString(runID) {
		return false, nil
	}
	if err := LockOwnerBudget(ctx, tx, owner); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `UPDATE budget_reservations
 SET status='released', reconciled_at=clock_timestamp()
 WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid AND status='active' AND reconciled_at IS NULL`,
		owner, runID)
	return tag.RowsAffected() == 1, err
}

// LoadBudgetWindow reads the rolling 24-hour unified budget snapshot for diagnostics.
func LoadBudgetWindow(ctx context.Context, q sqlQuerier, owner string, cfg Settings, providerQuotas map[string]QuotaInfo) (BudgetWindow, error) {
	out := BudgetWindow{
		WindowHours:         BudgetWindowHours,
		CloudCentsLimit:     cfg.DailyCents,
		DailyTokensLimit:    cfg.DailyTokens,
		MaxConcurrentCoding: cfg.MaxConcurrentCoding,
		QuotaStatus:         QuotaStatusUnknown,
		QuotaRemaining:      nil,
		ProviderQuotas:      providerQuotas,
		ByKind: map[string]TokenBreakdown{
			UsageKindInference: {},
			UsageKindCoding:    {},
			UsageKindExtract:   {},
		},
	}
	rows, err := q.Query(ctx, `SELECT kind, count(*), coalesce(sum(reserved_cents),0)::bigint,
 coalesce(sum(input_tokens),0)::bigint,
 coalesce(sum(output_tokens),0)::bigint,
 coalesce(sum(cached_input_tokens),0)::bigint,
 coalesce(sum(cache_creation_tokens),0)::bigint,
 coalesce(sum(CASE WHEN reconciled_at IS NOT NULL OR billable_tokens>0 THEN billable_tokens ELSE tokens END),0)::bigint,
 coalesce(sum(tokens),0)::bigint
 FROM ai_usage
 WHERE owner=$1 AND created_at>=now()-interval '24 hours'
 GROUP BY kind`, owner)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var b TokenBreakdown
		if err := rows.Scan(&kind, &b.Requests, &b.ReservedCents, &b.InputTokens, &b.OutputTokens,
			&b.CachedInputTokens, &b.CacheCreationTokens, &b.BillableTokens, &b.TotalTokens); err != nil {
			return out, err
		}
		out.ByKind[kind] = b
		out.CloudCentsUsed += b.ReservedCents
		out.InputTokens += b.InputTokens
		out.OutputTokens += b.OutputTokens
		out.CachedInputTokens += b.CachedInputTokens
		out.CacheCreationTokens += b.CacheCreationTokens
		out.BillableTokens += b.BillableTokens
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.TokensUsed = out.BillableTokens

	if err := q.QueryRow(ctx, `SELECT
 count(*) FILTER(WHERE kind='coding' AND status='active' AND expires_at>clock_timestamp()),
 coalesce(sum(reserved_cents) FILTER(WHERE status='active' AND expires_at>clock_timestamp()),0)::bigint,
 coalesce(sum(reserved_tokens) FILTER(WHERE status='active' AND expires_at>clock_timestamp()),0)::bigint
 FROM budget_reservations WHERE owner=$1`, owner).
		Scan(&out.ActiveCodingRuns, &out.ReservedCentsActive, &out.ReservedTokensAct); err != nil {
		return out, err
	}

	// Only report a known aggregate quota if at least one provider supplies one and none are unknown.
	if len(providerQuotas) > 0 {
		allKnown := true
		var sum int64
		for _, info := range providerQuotas {
			if info.Status != QuotaStatusKnown || info.Remaining == nil {
				allKnown = false
				break
			}
			sum += *info.Remaining
		}
		if allKnown {
			out.QuotaStatus = QuotaStatusKnown
			out.QuotaRemaining = &sum
		}
	}
	return out, nil
}
