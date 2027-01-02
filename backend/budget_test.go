package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"continuum/internal/core"
	"continuum/internal/home"
	"continuum/internal/tools"
)

func newTestUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func TestComputeTokenUsageNoDoubleCounting(t *testing.T) {
	// OpenAI / Codex / Grok inclusive: input_tokens (100) already includes cached (40).
	inc := core.ComputeTokenUsage(core.TokenModeInclusive, 100, 20, 40, 0)
	if inc.UncachedInputTokens != 60 || inc.BillableTokens != 80 || inc.TotalTokens != 120 {
		t.Fatalf("unexpected inclusive usage: %+v", inc)
	}
	// Inclusive with cached > input clamps uncached to 0 and never goes negative or double-counts.
	clamped := core.ComputeTokenUsage(core.TokenModeInclusive, 20, 10, 50, 5)
	if clamped.UncachedInputTokens != 0 || clamped.BillableTokens != 15 || clamped.TotalTokens != 65 {
		t.Fatalf("unexpected clamped inclusive usage: %+v", clamped)
	}
	// Anthropic / Claude exclusive: input_tokens (45) excludes cache_read (8) and cache_creation (6).
	exc := core.ComputeTokenUsage(core.TokenModeExclusive, 45, 12, 8, 6)
	if exc.UncachedInputTokens != 45 || exc.BillableTokens != 63 || exc.TotalTokens != 71 {
		t.Fatalf("unexpected exclusive usage: %+v", exc)
	}
	// Negative inputs are clamped to 0.
	neg := core.ComputeTokenUsage(core.TokenModeExclusive, -5, -1, -3, -2)
	if neg.InputTokens != 0 || neg.OutputTokens != 0 || neg.CachedInputTokens != 0 || neg.CacheCreationTokens != 0 || neg.BillableTokens != 0 || neg.TotalTokens != 0 {
		t.Fatalf("expected negatives clamped to 0, got %+v", neg)
	}
	if core.TokenModeForProvider("claude") != core.TokenModeExclusive ||
		core.TokenModeForProvider("claude-code") != core.TokenModeExclusive ||
		core.TokenModeForProvider("codex") != core.TokenModeInclusive ||
		core.TokenModeForProvider("grok") != core.TokenModeInclusive {
		t.Fatal("unexpected provider token mode mapping")
	}
	// Claude receipt with explicit cacheCreationTokens and legacy receipt recovering it from totalTokens.
	u1, _, _, ok1 := core.ExtractOutcomeUsage("claude", map[string]any{
		"usage": map[string]any{
			"inputTokens": 45, "cachedInputTokens": 8, "cacheCreationTokens": 6, "outputTokens": 12, "totalTokens": 71,
		},
	})
	if !ok1 || u1.CacheCreationTokens != 6 || u1.BillableTokens != 63 || u1.TotalTokens != 71 {
		t.Fatalf("unexpected claude explicit cache creation usage: %+v (ok=%v)", u1, ok1)
	}
	u2, _, _, ok2 := core.ExtractOutcomeUsage("claude", map[string]any{
		"usage": map[string]any{
			"inputTokens": 45, "cachedInputTokens": 8, "outputTokens": 12, "totalTokens": 71,
		},
	})
	if !ok2 || u2.CacheCreationTokens != 6 || u2.BillableTokens != 63 || u2.TotalTokens != 71 {
		t.Fatalf("unexpected claude recovered cache creation usage: %+v (ok=%v)", u2, ok2)
	}
	// Antigravity receipt with explicit thinkingTokens and legacy receipt recovering extra tokens from totalTokens.
	u3, _, _, ok3 := core.ExtractOutcomeUsage("antigravity", map[string]any{
		"usage": map[string]any{"inputTokens": 100, "outputTokens": 20, "thinkingTokens": 80, "totalTokens": 200},
	})
	if !ok3 || u3.BillableTokens != 200 || u3.TotalTokens != 200 {
		t.Fatalf("unexpected antigravity thinking usage: %+v (ok=%v)", u3, ok3)
	}
	u4, _, _, ok4 := core.ExtractOutcomeUsage("antigravity", map[string]any{
		"usage": map[string]any{"inputTokens": 100, "outputTokens": 20, "totalTokens": 200},
	})
	if !ok4 || u4.BillableTokens != 200 || u4.TotalTokens != 200 {
		t.Fatalf("unexpected antigravity recovered total usage: %+v (ok=%v)", u4, ok4)
	}
	// Gateway fallback always emits thinkingTokens (0 when omitted): excess totalTokens must still be recovered.
	u5, _, _, ok5 := core.ExtractOutcomeUsage("antigravity", map[string]any{
		"usage": map[string]any{"inputTokens": 100, "outputTokens": 20, "thinkingTokens": 0, "totalTokens": 200},
	})
	if !ok5 || u5.BillableTokens != 200 || u5.TotalTokens != 200 {
		t.Fatalf("unexpected antigravity zero-thinking excess total usage: %+v (ok=%v)", u5, ok5)
	}
	// Partial thinkingTokens plus additional uncategorized tokens in totalTokens must recover only the remaining excess.
	u6, _, _, ok6 := core.ExtractOutcomeUsage("antigravity", map[string]any{
		"usage": map[string]any{"inputTokens": 100, "outputTokens": 20, "thinkingTokens": 30, "totalTokens": 200},
	})
	if !ok6 || u6.BillableTokens != 200 || u6.TotalTokens != 200 {
		t.Fatalf("unexpected antigravity partial-thinking excess total usage: %+v (ok=%v)", u6, ok6)
	}
}

func TestHostedHomeInferRecordsCachedInputUsage(t *testing.T) {
	a := fixtureApp(t)
	u := register(t, a)
	var recorded core.TokenUsage
	svc := home.New(home.Deps{
		ReviewModelDisclosure: func(owner, model, token, purpose, checkpoint string, messages []map[string]string, limit int) (*core.MemoryDisclosure, bool) {
			return &core.MemoryDisclosure{Endpoint: "https://fixture.test/chat", Payload: "{}"}, true
		},
		ReserveModelCall: func(ctx context.Context, owner string, cfg core.Settings, disclosure *core.MemoryDisclosure) (int64, error) {
			return 1, nil
		},
		SendModelDisclosure: func(ctx context.Context, owner string, cfg core.Settings, disclosure *core.MemoryDisclosure, versions map[string]string, out any) (bool, error) {
			raw := []byte(`{"choices":[{"message":{"content":"{\"use\":\"search\",\"query\":\"atlas\"}"},"finish_reason":"stop"}],"usage":{"total_tokens":120,"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":80}}}`)
			return true, json.Unmarshal(raw, out)
		},
		RecordModelCallDetailed: func(ctx context.Context, owner string, id int64, usage core.TokenUsage, start time.Time, attempted, failed bool) error {
			recorded = usage
			return nil
		},
	})
	cfg := defaults()
	cfg.Inference = "cloud"
	cfg.Model = "gpt-5"
	state := &home.Checkpoint{ID: "cp-1", Model: "gpt-5", Started: time.Now()}
	if _, _, _, err := svc.HostedHomeInfer(t.Context(), u.owner, cfg, home.Input{Message: "hello"}, state, map[string]any{"question": "hello"}, 0); err != nil {
		t.Fatal(err)
	}
	if recorded.InputTokens != 100 || recorded.CachedInputTokens != 80 || recorded.OutputTokens != 20 || recorded.BillableTokens != 40 || recorded.TotalTokens != 120 {
		t.Fatalf("expected cache-aware hosted Home usage (billable=40, total=120), got %+v", recorded)
	}
}

func TestQuotaUnknownVsKnown(t *testing.T) {
	unknown := core.ClassifyQuota(nil)
	if unknown.Status != core.QuotaStatusUnknown || unknown.Remaining != nil {
		t.Fatalf("expected unknown quota, got %+v", unknown)
	}
	if core.HasKnownQuota(nil) || core.IsQuotaExhausted(nil) {
		t.Fatal("nil quota must never masquerade as known available or exhausted")
	}
	zero := int64(0)
	exhausted := core.ClassifyQuota(&zero)
	if exhausted.Status != core.QuotaStatusKnown || exhausted.Remaining == nil || *exhausted.Remaining != 0 {
		t.Fatalf("expected known exhausted quota, got %+v", exhausted)
	}
	if !core.HasKnownQuota(&zero) || !core.IsQuotaExhausted(&zero) {
		t.Fatal("zero quota must be known and exhausted")
	}
	avail := int64(250)
	known := core.ClassifyQuota(&avail)
	if known.Status != core.QuotaStatusKnown || known.Remaining == nil || *known.Remaining != 250 {
		t.Fatalf("expected known available quota, got %+v", known)
	}
	if !core.HasKnownQuota(&avail) || core.IsQuotaExhausted(&avail) {
		t.Fatal("positive quota must be known and not exhausted")
	}
}

func TestBudgetConcurrentContendersExactlyOneWins(t *testing.T) {
	t.Run("dailyCents_last_slot", func(t *testing.T) {
		a := fixtureApp(t)
		u := register(t, a)
		if _, err := a.db.Exec(t.Context(), `INSERT INTO ai_usage(owner,kind,model,tokens,billable_tokens,reserved_cents,reconciled_at)
 VALUES($1,'inference','fixture-cloud',10,10,1,now())`, u.owner); err != nil {
			t.Fatal(err)
		}
		const contenders = 8
		start := make(chan struct{})
		var won, rejected atomic.Int32
		var wg sync.WaitGroup
		wg.Add(contenders)
		for range contenders {
			go func() {
				defer wg.Done()
				<-start
				tx, err := a.db.Begin(t.Context())
				if err != nil {
					t.Errorf("begin: %v", err)
					return
				}
				defer tx.Rollback(t.Context())
				if err := lockOwner(t.Context(), tx, u.owner); err != nil {
					t.Errorf("lockOwner: %v", err)
					return
				}
				_, err = core.ReserveAIUsage(t.Context(), tx, u.owner, core.UsageKindInference, "fixture-cloud", 1, 0, 2, 0, "")
				if errors.Is(err, core.ErrDailyCentsExceeded) {
					rejected.Add(1)
					return
				}
				if err != nil {
					t.Errorf("reserve: %v", err)
					return
				}
				if err := tx.Commit(t.Context()); err != nil {
					t.Errorf("commit: %v", err)
					return
				}
				won.Add(1)
			}()
		}
		close(start)
		wg.Wait()
		if won.Load() != 1 || rejected.Load() != contenders-1 {
			t.Fatalf("expected exactly 1 winner and %d rejected, got won=%d rejected=%d", contenders-1, won.Load(), rejected.Load())
		}
	})

	t.Run("dailyTokens_last_slot", func(t *testing.T) {
		a := fixtureApp(t)
		u := register(t, a)
		if _, err := a.db.Exec(t.Context(), `INSERT INTO ai_usage(owner,kind,model,tokens,billable_tokens,reserved_cents,reconciled_at)
 VALUES($1,'inference','qwen3:4b',90,90,0,now())`, u.owner); err != nil {
			t.Fatal(err)
		}
		const contenders = 8
		start := make(chan struct{})
		var won, rejected atomic.Int32
		var wg sync.WaitGroup
		wg.Add(contenders)
		for range contenders {
			go func() {
				defer wg.Done()
				<-start
				tx, err := a.db.Begin(t.Context())
				if err != nil {
					t.Errorf("begin: %v", err)
					return
				}
				defer tx.Rollback(t.Context())
				if err := lockOwner(t.Context(), tx, u.owner); err != nil {
					t.Errorf("lockOwner: %v", err)
					return
				}
				id, err := core.ReserveAIUsage(t.Context(), tx, u.owner, core.UsageKindInference, "qwen3:4b", 0, 10, 0, 100, "")
				if errors.Is(err, core.ErrDailyTokensExceeded) {
					rejected.Add(1)
					return
				}
				if err != nil {
					t.Errorf("reserve: %v", err)
					return
				}
				if err := tx.Commit(t.Context()); err != nil {
					t.Errorf("commit: %v", err)
					return
				}
				_ = id
				won.Add(1)
			}()
		}
		close(start)
		wg.Wait()
		if won.Load() != 1 || rejected.Load() != contenders-1 {
			t.Fatalf("expected exactly 1 winner and %d rejected, got won=%d rejected=%d", contenders-1, won.Load(), rejected.Load())
		}
	})

	t.Run("maxConcurrentCoding_last_slot", func(t *testing.T) {
		a := fixtureApp(t)
		u := register(t, a)
		const contenders = 8
		start := make(chan struct{})
		var won, rejected atomic.Int32
		var wg sync.WaitGroup
		wg.Add(contenders)
		for range contenders {
			runID := newTestUUID()
			go func() {
				defer wg.Done()
				<-start
				tx, err := a.db.Begin(t.Context())
				if err != nil {
					t.Errorf("begin: %v", err)
					return
				}
				defer tx.Rollback(t.Context())
				if err := lockOwner(t.Context(), tx, u.owner); err != nil {
					t.Errorf("lockOwner: %v", err)
					return
				}
				_, err = core.ReserveCodingBudget(t.Context(), tx, u.owner, runID, 1, 0, time.Now().Add(10*time.Minute))
				if errors.Is(err, core.ErrCodingConcurrencyExceeded) {
					rejected.Add(1)
					return
				}
				if err != nil {
					t.Errorf("reserve coding: %v", err)
					return
				}
				if err := tx.Commit(t.Context()); err != nil {
					t.Errorf("commit: %v", err)
					return
				}
				won.Add(1)
			}()
		}
		close(start)
		wg.Wait()
		if won.Load() != 1 || rejected.Load() != contenders-1 {
			t.Fatalf("expected exactly 1 coding slot winner and %d rejected, got won=%d rejected=%d", contenders-1, won.Load(), rejected.Load())
		}
	})

	t.Run("coding_dailyTokens_reserves_headroom", func(t *testing.T) {
		a := fixtureApp(t)
		u := register(t, a)
		if _, err := a.db.Exec(t.Context(), `INSERT INTO ai_usage(owner,kind,model,tokens,billable_tokens,reserved_cents,reconciled_at)
 VALUES($1,'inference','qwen3:4b',4999,4999,0,now())`, u.owner); err != nil {
			t.Fatal(err)
		}
		tx1, err := a.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx1.Rollback(t.Context())
		if _, err := core.ReserveCodingBudget(t.Context(), tx1, u.owner, newTestUUID(), 4, 5000, time.Now().Add(10*time.Minute)); err != nil {
			t.Fatalf("expected first coding run to claim last token headroom, got %v", err)
		}
		if err := tx1.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		tx2, err := a.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx2.Rollback(t.Context())
		if _, err := core.ReserveCodingBudget(t.Context(), tx2, u.owner, newTestUUID(), 4, 5000, time.Now().Add(10*time.Minute)); !errors.Is(err, core.ErrDailyTokensExceeded) {
			t.Fatalf("expected second concurrent coding run rejected with ErrDailyTokensExceeded, got %v", err)
		}
	})

	t.Run("inference_zero_reserve_defaults_headroom", func(t *testing.T) {
		a := fixtureApp(t)
		u := register(t, a)
		if _, err := a.db.Exec(t.Context(), `INSERT INTO ai_usage(owner,kind,model,tokens,billable_tokens,reserved_cents,reconciled_at)
 VALUES($1,'inference','gpt-5',90,90,0,now())`, u.owner); err != nil {
			t.Fatal(err)
		}
		tx1, err := a.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx1.Rollback(t.Context())
		if _, err := core.ReserveAIUsage(t.Context(), tx1, u.owner, core.UsageKindInference, "gpt-5", 0, 0, 0, 100, ""); err != nil {
			t.Fatalf("expected first inference call with reserveTokens=0 to reserve remaining headroom, got %v", err)
		}
		if err := tx1.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		tx2, err := a.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx2.Rollback(t.Context())
		if _, err := core.ReserveAIUsage(t.Context(), tx2, u.owner, core.UsageKindInference, "gpt-5", 0, 0, 0, 100, ""); !errors.Is(err, core.ErrDailyTokensExceeded) {
			t.Fatalf("expected second overlapping inference call rejected with ErrDailyTokensExceeded, got %v", err)
		}
	})

	t.Run("coding_dailyCents_enforced", func(t *testing.T) {
		a := fixtureApp(t)
		u := register(t, a)
		if _, err := a.db.Exec(t.Context(), `INSERT INTO ai_usage(owner,kind,model,tokens,billable_tokens,reserved_cents,reconciled_at)
 VALUES($1,'inference','gpt-5',50,50,10,now())`, u.owner); err != nil {
			t.Fatal(err)
		}
		tx1, err := a.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx1.Rollback(t.Context())
		if _, err := core.ReserveCodingBudget(t.Context(), tx1, u.owner, newTestUUID(), 4, 0, time.Now().Add(10*time.Minute), 10); !errors.Is(err, core.ErrDailyCentsExceeded) {
			t.Fatalf("expected coding run rejected when dailyCents exhausted, got %v", err)
		}
		_ = tx1.Rollback(t.Context())
		tx2, err := a.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx2.Rollback(t.Context())
		runID := newTestUUID()
		if _, err := core.ReserveCodingBudget(t.Context(), tx2, u.owner, runID, 4, 0, time.Now().Add(10*time.Minute), 11); err != nil {
			t.Fatalf("expected coding run admitted with 1 cent remaining, got %v", err)
		}
		if _, err := core.ReserveCodingBudget(t.Context(), tx2, u.owner, newTestUUID(), 4, 0, time.Now().Add(10*time.Minute), 11); !errors.Is(err, core.ErrDailyCentsExceeded) {
			t.Fatalf("expected second overlapping coding run rejected after last cent reserved, got %v", err)
		}
		_ = tx2.Rollback(t.Context())
		tx3, err := a.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx3.Rollback(t.Context())
		if _, err := core.ReserveCodingBudget(t.Context(), tx3, u.owner, newTestUUID(), 4, 0, time.Now().Add(10*time.Minute), 0); !errors.Is(err, core.ErrDailyCentsExceeded) {
			t.Fatalf("expected coding run rejected when dailyCents is explicitly zero, got %v", err)
		}
	})
}

func TestBudgetLocalOllamaExemptFromDailyCents(t *testing.T) {
	a := fixtureApp(t)
	u := register(t, a)
	if _, err := a.db.Exec(t.Context(), `INSERT INTO ai_usage(owner,kind,model,tokens,billable_tokens,reserved_cents,reconciled_at)
 VALUES($1,'inference','fixture-cloud',500,500,500,now())`, u.owner); err != nil {
		t.Fatal(err)
	}
	id, err := a.reserveModelCall(t.Context(), u.owner, settings{Inference: "ollama", Model: "qwen3:4b", DailyCents: 100}, nil)
	if err != nil || id == 0 {
		t.Fatalf("expected local $0 Ollama call to bypass exhausted dailyCents, got id=%d err=%v", id, err)
	}
	usage := core.ComputeTokenUsage(core.TokenModeInclusive, 30, 12, 10, 0)
	if err := a.recordModelCallDetailed(t.Context(), u.owner, id, usage, time.Now().Add(-10*time.Millisecond), true, false); err != nil {
		t.Fatal(err)
	}
	var billable, cached int
	var cents int64
	if err := a.db.QueryRow(t.Context(), `SELECT billable_tokens,cached_input_tokens,reserved_cents::bigint FROM ai_usage WHERE owner=$1 AND id=$2`, u.owner, id).Scan(&billable, &cached, &cents); err != nil {
		t.Fatal(err)
	}
	if billable != 32 || cached != 10 || cents != 0 {
		t.Fatalf("expected billable=32 cached=10 cents=0, got billable=%d cached=%d cents=%d", billable, cached, cents)
	}
}

func TestBudgetIdempotentSingleReconciliation(t *testing.T) {
	a := fixtureApp(t)
	u := register(t, a)
	ctx := t.Context()

	// Inference usage single reconciliation.
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := core.ReserveAIUsage(ctx, tx, u.owner, core.UsageKindInference, "gpt-5", 2, 0, 100, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	first := core.ComputeTokenUsage(core.TokenModeInclusive, 100, 20, 40, 0)
	second := core.ComputeTokenUsage(core.TokenModeInclusive, 999, 999, 0, 0)
	applied, err := core.ReconcileAIUsage(ctx, a.db, u.owner, id, first, 25, true, false)
	if err != nil || !applied {
		t.Fatalf("first reconcile expected applied=true, got applied=%v err=%v", applied, err)
	}
	applied, err = core.ReconcileAIUsage(ctx, a.db, u.owner, id, second, 999, false, true)
	if err != nil || applied {
		t.Fatalf("second reconcile must be no-op (applied=false), got applied=%v err=%v", applied, err)
	}
	var gotTokens, gotBillable int
	var gotFailed bool
	var gotCents int64
	if err := a.db.QueryRow(ctx, `SELECT tokens,billable_tokens,failed,reserved_cents::bigint FROM ai_usage WHERE owner=$1 AND id=$2`, u.owner, id).Scan(&gotTokens, &gotBillable, &gotFailed, &gotCents); err != nil {
		t.Fatal(err)
	}
	if gotTokens != 120 || gotBillable != 80 || gotFailed || gotCents != 2 {
		t.Fatalf("second reconcile mutated row: tokens=%d billable=%d failed=%v cents=%d", gotTokens, gotBillable, gotFailed, gotCents)
	}

	// Coding reservation + outcome single reconciliation (Anthropic exclusive cache mode).
	runID := newTestUUID()
	tx2, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReserveCodingBudget(ctx, tx2, u.owner, runID, 1, 0, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	outcome := map[string]any{
		"elapsedMs": float64(420),
		"usage": map[string]any{
			"inputTokens":         float64(45),
			"outputTokens":        float64(12),
			"cachedInputTokens":   float64(8),
			"cacheCreationTokens": float64(6),
			"costUSD":             float64(0.05),
		},
	}
	rec1, err := core.ReconcileCodingBudget(ctx, tx2, u.owner, runID, "claude-fixture", "claude", outcome, false)
	if err != nil || !rec1 {
		t.Fatalf("first coding reconcile expected true, got %v %v", rec1, err)
	}
	rec2, err := core.ReconcileCodingBudget(ctx, tx2, u.owner, runID, "claude-fixture", "claude", outcome, true)
	if err != nil || rec2 {
		t.Fatalf("second coding reconcile must be no-op, got %v %v", rec2, err)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var count, billable int
	var cents int64
	if err := a.db.QueryRow(ctx, `SELECT count(*), coalesce(sum(billable_tokens),0), coalesce(sum(reserved_cents),0)::bigint FROM ai_usage WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid`, u.owner, runID).Scan(&count, &billable, &cents); err != nil {
		t.Fatal(err)
	}
	if count != 1 || billable != 63 || cents != 5 {
		t.Fatalf("unexpected coding ai_usage reconciliation: count=%d billable=%d cents=%d", count, billable, cents)
	}
}

func TestBudgetExpiredReservationReleasesCodingSlot(t *testing.T) {
	a := fixtureApp(t)
	u := register(t, a)
	ctx := t.Context()

	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	expiredRunID := newTestUUID()
	if _, err := core.ReserveCodingBudget(ctx, tx, u.owner, expiredRunID, 1, 0, time.Now().Add(-1*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Fresh reservation must succeed because the expired reservation is automatically released.
	freshRunID := newTestUUID()
	if _, err := core.ReserveCodingBudget(ctx, tx, u.owner, freshRunID, 1, 0, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatalf("expected expired reservation cleanup to free slot: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var oldStatus, newStatus string
	if err := a.db.QueryRow(ctx, `SELECT status FROM budget_reservations WHERE owner=$1 AND run_id=$2::uuid`, u.owner, expiredRunID).Scan(&oldStatus); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT status FROM budget_reservations WHERE owner=$1 AND run_id=$2::uuid`, u.owner, freshRunID).Scan(&newStatus); err != nil {
		t.Fatal(err)
	}
	if oldStatus != core.ReservationReleased || newStatus != core.ReservationActive {
		t.Fatalf("unexpected statuses: old=%s new=%s", oldStatus, newStatus)
	}
}

func TestSettingsBudgetValidationAndDiagnostics(t *testing.T) {
	a := fixtureApp(t)
	u := register(t, a)
	ctx := t.Context()

	var def settings
	u.call("GET", "settings", nil, 200, &def)
	if def.DailyCents != 100 || def.DailyTokens != 0 || def.MaxConcurrentCoding != 0 {
		t.Fatalf("unexpected default budget settings: %+v", def)
	}
	u.call("PATCH", "settings", map[string]any{"dailyTokens": -1}, 400, nil)
	u.call("PATCH", "settings", map[string]any{"maxConcurrentCoding": -1}, 400, nil)
	u.call("PATCH", "settings", map[string]any{"maxConcurrentCoding": 101}, 400, nil)
	u.call("PATCH", "settings", map[string]any{"dailyTokens": 5000, "maxConcurrentCoding": 2}, 200, nil)
	// Verify zeroing optional budget limits persists and restores unlimited operation.
	var zeroed settings
	u.call("PATCH", "settings", map[string]any{"dailyTokens": 0, "maxConcurrentCoding": 0}, 200, &zeroed)
	if zeroed.DailyTokens != 0 || zeroed.MaxConcurrentCoding != 0 {
		t.Fatalf("expected zeroed budget limits, got %+v", zeroed)
	}
	u.call("GET", "settings", nil, 200, &zeroed)
	if zeroed.DailyTokens != 0 || zeroed.MaxConcurrentCoding != 0 {
		t.Fatalf("expected persisted zero budget limits after GET, got %+v", zeroed)
	}
	u.call("PATCH", "settings", map[string]any{"dailyTokens": 5000, "maxConcurrentCoding": 2}, 200, nil)

	spool := t.TempDir()
	regPath := filepath.Join(spool, "registry", "status.json")
	if err := os.MkdirAll(filepath.Dir(regPath), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODING_OWNER_ID", u.owner)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", regPath)
	rawReg, _ := json.Marshal(map[string]any{
		"updatedAt":    time.Now().UTC().Format(time.RFC3339),
		"repositories": map[string]string{"rokohli/continuum": strings.Repeat("b", 40)},
		"providers": []map[string]any{
			{"agent": "codex", "model": "gpt-5", "intents": []string{"coding"}, "quotaRemaining": nil},
		},
	})
	if err := os.WriteFile(regPath, rawReg, 0o644); err != nil {
		t.Fatal(err)
	}

	// Insert one inference row, one coding row, and one fully-cached reconciled row (billable=0, total>0).
	if _, err := a.db.Exec(ctx, `INSERT INTO ai_usage(owner,kind,model,tokens,input_tokens,output_tokens,cached_input_tokens,cache_creation_tokens,billable_tokens,reserved_cents,reconciled_at)
 VALUES($1,'inference','gpt-5',120,100,20,40,0,80,3,now()),
       ($1,'coding','claude-fixture',71,45,12,8,6,63,5,now()),
       ($1,'inference','gpt-5',50,50,0,50,0,0,1,now())`, u.owner); err != nil {
		t.Fatal(err)
	}
	var diag struct {
		Budget core.BudgetWindow `json:"budget"`
	}
	u.call("GET", "diagnostics", nil, 200, &diag)
	b := diag.Budget
	if b.WindowHours != 24 || b.CloudCentsUsed != 9 || b.CloudCentsLimit != 100 ||
		b.DailyTokensLimit != 5000 || b.MaxConcurrentCoding != 2 ||
		b.BillableTokens != 143 || b.CachedInputTokens != 98 || b.CacheCreationTokens != 6 ||
		b.InputTokens != 195 || b.OutputTokens != 32 ||
		b.QuotaStatus != core.QuotaStatusUnknown || b.QuotaRemaining != nil {
		t.Fatalf("unexpected diagnostics budget window: %+v", b)
	}
	if b.ProviderQuotas["codex"].Status != core.QuotaStatusUnknown || b.ProviderQuotas["codex"].Remaining != nil {
		t.Fatalf("expected codex quota unknown, got %+v", b.ProviderQuotas)
	}
	if b.ByKind["inference"].BillableTokens != 80 || b.ByKind["coding"].BillableTokens != 63 {
		t.Fatalf("unexpected byKind breakdown: %+v", b.ByKind)
	}
}

func TestMigration037To039PreservesExistingUsage(t *testing.T) {
	base := fixtureApp(t)
	ctx := t.Context()
	// Create an isolated schema inside the fixture DB so we can replay 001..037 -> insert -> 039.
	schemaName := "p203_mig_" + strings.ReplaceAll(newTestUUID(), "-", "")
	if _, err := base.db.Exec(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = base.db.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
	}()
	conn, err := base.db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), "SET search_path TO public")
	}()

	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if name > "037.sql" {
			continue
		}
		raw, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	var owner string
	if err := conn.QueryRow(ctx, `INSERT INTO users(email,password) VALUES('legacy@example.test','hash') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	var legacyID int64
	if err := conn.QueryRow(ctx, `INSERT INTO ai_usage(owner,model,tokens,reserved_cents,failed) VALUES($1,'legacy-model',250,4,false) RETURNING id`, owner).Scan(&legacyID); err != nil {
		t.Fatal(err)
	}
	mig039, err := migrations.ReadFile("migrations/039.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, string(mig039)); err != nil {
		t.Fatalf("apply 039.sql directly after 037.sql: %v", err)
	}
	var kind, model string
	var tokens, billable int
	var cents int64
	if err := conn.QueryRow(ctx, `SELECT kind,model,tokens,billable_tokens,reserved_cents::bigint FROM ai_usage WHERE id=$1`, legacyID).
		Scan(&kind, &model, &tokens, &billable, &cents); err != nil {
		t.Fatal(err)
	}
	if kind != "inference" || model != "legacy-model" || tokens != 250 || billable != 250 || cents != 4 {
		t.Fatalf("legacy ai_usage row altered unexpectedly: kind=%s model=%s tokens=%d billable=%d cents=%d", kind, model, tokens, billable, cents)
	}
	// Verify budget_reservations table exists and is usable.
	if _, err := conn.Exec(ctx, `INSERT INTO budget_reservations(owner,kind,expires_at) VALUES($1,'coding',now()+interval '5 minutes')`, owner); err != nil {
		t.Fatalf("budget_reservations insert failed: %v", err)
	}
}

func TestFinalizeRunUncertainCodingRetainsReservation(t *testing.T) {
	a := fixtureApp(t)
	ctx := t.Context()
	u := register(t, a)

	p := tools.Action{Repository: "rokohli/continuum", Agent: "codex", Model: "gpt-5"}
	pRaw, _ := json.Marshal(p)
	var runID string
	if err := a.db.QueryRow(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state,started_at)
 VALUES($1,'coding.run',$2::jsonb,$3,'executing',now()) RETURNING id::text`, u.owner, pRaw, digest(pRaw)).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	var jobID, lease string
	if err := a.db.QueryRow(ctx, `INSERT INTO jobs(owner,kind,target,lease_token,lease_until)
 VALUES($1,'run',$2,gen_random_uuid(),now()+interval '30 seconds') RETURNING id::text,lease_token::text`, u.owner, runID).Scan(&jobID, &lease); err != nil {
		t.Fatal(err)
	}

	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := core.ReserveCodingBudget(ctx, tx, u.owner, runID, 1, 5000, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	j := job{id: jobID, owner: u.owner, kind: "run", target: runID, lease: lease, attempt: 1}
	r := runRecord{ID: runID, Owner: u.owner, Tool: "coding.run", Payload: p, State: "executing"}
	uncOutcome := effect{result: map[string]any{"error": "Runner did not confirm that the sandbox stopped"}}
	if err := a.finalizeRun(ctx, tx, j, r, "uncertain", uncOutcome); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// Reservation must still be active with reserved_tokens intact, blocking a second run with maxConcurrentCoding=1.
	var status string
	var reservedTokens int64
	if err := a.db.QueryRow(ctx, `SELECT status,reserved_tokens FROM budget_reservations WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid`, u.owner, runID).Scan(&status, &reservedTokens); err != nil {
		t.Fatal(err)
	}
	if status != core.ReservationActive || reservedTokens <= 0 {
		t.Fatalf("expected uncertain coding reservation kept active with token headroom, got status=%q reservedTokens=%d", status, reservedTokens)
	}
	tx2, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx)
	if _, err := core.ReserveCodingBudget(ctx, tx2, u.owner, newTestUUID(), 1, 5000, time.Now().Add(10*time.Minute)); !errors.Is(err, core.ErrCodingConcurrencyExceeded) {
		t.Fatalf("expected second coding run blocked while uncertain reservation active, got %v", err)
	}
}

func TestBudgetMissingPricingRetainsAllowanceAndUncertainUsageKeepsSlot(t *testing.T) {
	a := fixtureApp(t)
	ctx := t.Context()
	u := register(t, a)

	// 1. Omitted costUSD on a coding receipt retains reserved_cents so dailyCents=1 cannot be recycled.
	runNoPrice := newTestUUID()
	tx1, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReserveCodingBudget(ctx, tx1, u.owner, runNoPrice, 2, 0, time.Now().Add(10*time.Minute), 1); err != nil {
		_ = tx1.Rollback(ctx)
		t.Fatal(err)
	}
	noPriceOutcome := map[string]any{"usage": map[string]any{"inputTokens": 200, "outputTokens": 50}}
	if _, err := core.ReconcileCodingBudget(ctx, tx1, u.owner, runNoPrice, "codex-mini", "codex", noPriceOutcome, false); err != nil {
		_ = tx1.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx1.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var recordedCents int64
	if err := a.db.QueryRow(ctx, `SELECT reserved_cents::bigint FROM ai_usage WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid`, u.owner, runNoPrice).Scan(&recordedCents); err != nil {
		t.Fatal(err)
	}
	if recordedCents != 1 {
		t.Fatalf("expected omitted costUSD to retain reservation allowance of 1 cent, got %d", recordedCents)
	}
	txCheck, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer txCheck.Rollback(ctx)
	if _, err := core.ReserveCodingBudget(ctx, txCheck, u.owner, newTestUUID(), 2, 0, time.Now().Add(10*time.Minute), 1); !errors.Is(err, core.ErrDailyCentsExceeded) {
		t.Fatalf("expected next coding run rejected after omitted-pricing run consumed dailyCents=1, got %v", err)
	}
	_ = txCheck.Rollback(ctx)

	// 2. Explicit costUSD=0 IS honored as zero cents.
	runZeroPrice := newTestUUID()
	txZero, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReserveCodingBudget(ctx, txZero, u.owner, runZeroPrice, 2, 0, time.Now().Add(10*time.Minute), 5); err != nil {
		_ = txZero.Rollback(ctx)
		t.Fatal(err)
	}
	zeroOutcome := map[string]any{"usage": map[string]any{"inputTokens": 100, "outputTokens": 20, "costUSD": 0.0}}
	if _, err := core.ReconcileCodingBudget(ctx, txZero, u.owner, runZeroPrice, "local", "ollama", zeroOutcome, false); err != nil {
		_ = txZero.Rollback(ctx)
		t.Fatal(err)
	}
	if err := txZero.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT reserved_cents::bigint FROM ai_usage WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid`, u.owner, runZeroPrice).Scan(&recordedCents); err != nil {
		t.Fatal(err)
	}
	if recordedCents != 0 {
		t.Fatalf("expected explicit costUSD=0 to record 0 cents, got %d", recordedCents)
	}

	// 2b. Positive sub-cent costUSD (e.g. $0.004) rounds conservatively upward to 1 cent so dailyCents=1 cannot be recycled.
	uSub := register(t, a)
	runSub := newTestUUID()
	txSub, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReserveCodingBudget(ctx, txSub, uSub.owner, runSub, 2, 0, time.Now().Add(10*time.Minute), 1); err != nil {
		_ = txSub.Rollback(ctx)
		t.Fatal(err)
	}
	subOutcome := map[string]any{"usage": map[string]any{"inputTokens": 100, "outputTokens": 20, "costUSD": 0.004}}
	if _, err := core.ReconcileCodingBudget(ctx, txSub, uSub.owner, runSub, "claude-sonnet", "claude", subOutcome, false); err != nil {
		_ = txSub.Rollback(ctx)
		t.Fatal(err)
	}
	if err := txSub.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT reserved_cents::bigint FROM ai_usage WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid`, uSub.owner, runSub).Scan(&recordedCents); err != nil {
		t.Fatal(err)
	}
	if recordedCents != 1 {
		t.Fatalf("expected positive sub-cent costUSD=0.004 to record 1 cent, got %d", recordedCents)
	}
	txSubCheck, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReserveCodingBudget(ctx, txSubCheck, uSub.owner, newTestUUID(), 2, 0, time.Now().Add(10*time.Minute), 1); !errors.Is(err, core.ErrDailyCentsExceeded) {
		_ = txSubCheck.Rollback(ctx)
		t.Fatalf("expected next coding run rejected after $0.004 run consumed dailyCents=1, got %v", err)
	}
	_ = txSubCheck.Rollback(ctx)

	// 3. Uncertain stop with partial gateway usage records usage BUT keeps concurrency slot active;
	// subsequent confirmed settlement transitions the reservation and updates the single ai_usage row.
	u2 := register(t, a)
	runUnc := newTestUUID()
	txU, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReserveCodingBudget(ctx, txU, u2.owner, runUnc, 1, 5000, time.Now().Add(10*time.Minute), 5); err != nil {
		_ = txU.Rollback(ctx)
		t.Fatal(err)
	}
	partial := map[string]any{"usage": map[string]any{"inputTokens": 120, "outputTokens": 30}}
	if _, err := core.RecordUncertainCodingUsage(ctx, txU, u2.owner, runUnc, "codex-mini", "codex", partial); err != nil {
		_ = txU.Rollback(ctx)
		t.Fatal(err)
	}
	if err := txU.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var uncStatus string
	if err := a.db.QueryRow(ctx, `SELECT status FROM budget_reservations WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid`, u2.owner, runUnc).Scan(&uncStatus); err != nil {
		t.Fatal(err)
	}
	if uncStatus != core.ReservationActive {
		t.Fatalf("expected uncertain stop with partial usage to keep reservation active, got %q", uncStatus)
	}
	txBlock, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReserveCodingBudget(ctx, txBlock, u2.owner, newTestUUID(), 1, 5000, time.Now().Add(10*time.Minute), 5); !errors.Is(err, core.ErrCodingConcurrencyExceeded) {
		_ = txBlock.Rollback(ctx)
		t.Fatalf("expected second run blocked while unconfirmed stop with usage holds slot, got %v", err)
	}
	_ = txBlock.Rollback(ctx)

	// Confirm termination later -> transitions reservation to reconciled, keeps reserved_cents=1 on omitted pricing, single row.
	txFinal, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	final := map[string]any{"usage": map[string]any{"inputTokens": 200, "outputTokens": 80}}
	if _, err := core.ReconcileCodingBudget(ctx, txFinal, u2.owner, runUnc, "codex-mini", "codex", final, true); err != nil {
		_ = txFinal.Rollback(ctx)
		t.Fatal(err)
	}
	if err := txFinal.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var usageRows int
	var finalBillable, finalCents int64
	if err := a.db.QueryRow(ctx, `SELECT count(*), coalesce(sum(billable_tokens),0)::bigint, coalesce(sum(reserved_cents),0)::bigint
 FROM ai_usage WHERE owner=$1 AND kind='coding' AND run_id=$2::uuid`, u2.owner, runUnc).Scan(&usageRows, &finalBillable, &finalCents); err != nil {
		t.Fatal(err)
	}
	if usageRows != 1 || finalBillable != 280 || finalCents != 1 {
		t.Fatalf("expected 1 finalized usage row (billable=280, cents=1), got rows=%d billable=%d cents=%d", usageRows, finalBillable, finalCents)
	}
}

func TestHomeInferPropagatesBudgetErrors(t *testing.T) {
	a := fixtureApp(t)
	ctx := t.Context()
	u := register(t, a)

	for _, want := range []error{core.ErrDailyTokensExceeded, core.ErrDailyCentsExceeded} {
		svc := home.New(home.Deps{
			ReviewModelDisclosure: func(owner, model, token, purpose, checkpoint string, messages []map[string]string, limit int) (*core.MemoryDisclosure, bool) {
				return &core.MemoryDisclosure{Endpoint: "https://fixture.test/chat", Payload: "{}"}, true
			},
			ReserveModelCall: func(ctx context.Context, owner string, cfg core.Settings, disclosure *core.MemoryDisclosure) (int64, error) {
				return 0, want
			},
		})
		if _, _, err := svc.HomeInfer(ctx, u.owner, core.Settings{Inference: "ollama", Model: "qwen3:4b"}, map[string]any{"question": "hi"}); !errors.Is(err, want) {
			t.Fatalf("HomeInfer masked budget error: want %v, got %v", want, err)
		}
		state := &home.Checkpoint{ID: "cp-1", Model: "gpt-5", Started: time.Now()}
		if _, _, _, err := svc.HostedHomeInfer(ctx, u.owner, core.Settings{Inference: "cloud", Model: "gpt-5"}, home.Input{Message: "hi"}, state, map[string]any{"question": "hi"}, 0); !errors.Is(err, want) {
			t.Fatalf("HostedHomeInfer masked budget error: want %v, got %v", want, err)
		}
	}

	// End-to-end: real POST /api/assistant/turn hits reserveModelCall with exhausted dailyTokens.
	t.Setenv("OLLAMA_URL", "http://localhost:11434")
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"qwen3:4b"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		default:
			t.Fatalf("budget exhaustion should prevent /api/chat call, got %s", r.URL.Path)
			return nil, nil
		}
	})
	u.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "qwen3:4b", "dailyTokens": 100}, 200, nil)
	if _, err := a.db.Exec(ctx, `INSERT INTO ai_usage(owner,kind,model,tokens,input_tokens,output_tokens,billable_tokens,reconciled_at)
 VALUES($1,'inference','qwen3:4b',100,80,20,100,now())`, u.owner); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Answer string `json:"answer"`
	}
	u.call("POST", "assistant/turn", map[string]any{"thread": "new", "message": "What is my status?"}, 200, &reply)
	if !strings.Contains(reply.Answer, core.ErrDailyTokensExceeded.Error()) {
		t.Fatalf("expected /api/assistant/turn to surface %q, got %q", core.ErrDailyTokensExceeded.Error(), reply.Answer)
	}
}
