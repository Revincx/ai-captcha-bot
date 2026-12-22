package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func TestDecisionCache_TwoTierAndExpiry(t *testing.T) {
	ctx := context.Background()
	db, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	c := NewDecisionCache(db.Cache, config.CacheKeyUserGroup, 100, nil)
	c.nowFn = func() time.Time { return now }

	var calls atomic.Int32
	compute := func(context.Context) (*domain.EvaluationResult, error) {
		calls.Add(1)
		return &domain.EvaluationResult{CompositeRisk: 0.12, Verdict: domain.VerdictApprove}, nil
	}
	params := KeyParams{ChatID: -100, UserID: 7, ProviderName: "a", Model: "m", PolicyFingerprint: "pf", ProfileHash: "h1"}

	// First call: miss
	r1, err := c.GetOrCompute(ctx, params, time.Hour, compute)
	if err != nil || r1.FromCache || calls.Load() != 1 {
		t.Fatalf("first call unexpected: r1=%+v calls=%d err=%v", r1, calls.Load(), err)
	}

	// Second call: L1 hit (even if ProfileHash changes in user_group mode)
	params2 := params
	params2.ProfileHash = "h2"
	r2, err := c.GetOrCompute(ctx, params2, time.Hour, compute)
	if err != nil || !r2.FromCache || calls.Load() != 1 {
		t.Fatalf("second call expected L1 hit: r2=%+v calls=%d err=%v", r2, calls.Load(), err)
	}

	// New cache instance sharing same SQLite: L2 hit
	c2 := NewDecisionCache(db.Cache, config.CacheKeyUserGroup, 100, nil)
	c2.nowFn = func() time.Time { return now }
	r3, err := c2.GetOrCompute(ctx, params, time.Hour, compute)
	if err != nil || !r3.FromCache || calls.Load() != 1 {
		t.Fatalf("third call expected L2 hit: r3=%+v calls=%d err=%v", r3, calls.Load(), err)
	}

	// Advance past TTL: miss again
	now = now.Add(2 * time.Hour)
	r4, err := c2.GetOrCompute(ctx, params, time.Hour, compute)
	if err != nil || r4.FromCache || calls.Load() != 2 {
		t.Fatalf("fourth call expected expired miss: r4=%+v calls=%d err=%v", r4, calls.Load(), err)
	}
}

func TestDecisionCache_ProfileAwareKey(t *testing.T) {
	c := NewDecisionCache(nil, config.CacheKeyProfileAware, 10, nil)
	p1 := KeyParams{ChatID: -100, UserID: 7, ProviderName: "a", Model: "m", PolicyFingerprint: "pf", ProfileHash: "h1"}
	p2 := p1
	p2.ProfileHash = "h2"
	if c.BuildKey(p1) == c.BuildKey(p2) {
		t.Fatal("profile_aware mode must produce different keys when ProfileHash changes")
	}
}

func TestDecisionCache_SingleflightDeduplication(t *testing.T) {
	c := NewDecisionCache(nil, config.CacheKeyUserGroup, 10, nil)
	var calls atomic.Int32
	params := KeyParams{ChatID: -100, UserID: 99, ProviderName: "a", Model: "m", PolicyFingerprint: "pf"}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.GetOrCompute(context.Background(), params, time.Hour, func(context.Context) (*domain.EvaluationResult, error) {
				calls.Add(1)
				time.Sleep(40 * time.Millisecond)
				return &domain.EvaluationResult{CompositeRisk: 0.3}, nil
			})
			if err != nil {
				t.Errorf("GetOrCompute error: %v", err)
			}
		}()
	}
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("expected singleflight to execute compute once, got %d", calls.Load())
	}
}

func TestDecisionCache_InvalidateUserAndGroup(t *testing.T) {
	ctx := context.Background()
	db, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer db.Close()

	c := NewDecisionCache(db.Cache, config.CacheKeyUserGroup, 10, nil)
	var calls atomic.Int32
	fn := func(context.Context) (*domain.EvaluationResult, error) {
		calls.Add(1)
		return &domain.EvaluationResult{}, nil
	}
	p1 := KeyParams{ChatID: -1, UserID: 1, ProviderName: "a", Model: "m", PolicyFingerprint: "pf"}
	p2 := KeyParams{ChatID: -1, UserID: 2, ProviderName: "a", Model: "m", PolicyFingerprint: "pf"}

	_, _ = c.GetOrCompute(ctx, p1, time.Hour, fn)
	_, _ = c.GetOrCompute(ctx, p2, time.Hour, fn)
	if calls.Load() != 2 {
		t.Fatalf("expected 2 calls, got %d", calls.Load())
	}

	if _, err := c.InvalidateUser(ctx, -1, 1); err != nil {
		t.Fatalf("InvalidateUser: %v", err)
	}
	_, _ = c.GetOrCompute(ctx, p1, time.Hour, fn)
	_, _ = c.GetOrCompute(ctx, p2, time.Hour, fn)
	if calls.Load() != 3 {
		t.Fatalf("expected only user 1 recomputed (3 calls), got %d", calls.Load())
	}

	if _, err := c.InvalidateGroup(ctx, -1); err != nil {
		t.Fatalf("InvalidateGroup: %v", err)
	}
	_, _ = c.GetOrCompute(ctx, p2, time.Hour, fn)
	if calls.Load() != 4 {
		t.Fatalf("expected user 2 recomputed after group clear (4 calls), got %d", calls.Load())
	}
}

func TestDecisionCache_GetReadOnlyAndPromotion(t *testing.T) {
	ctx := context.Background()
	db, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	writer := NewDecisionCache(db.Cache, config.CacheKeyUserGroup, 10, nil)
	writer.nowFn = func() time.Time { return now }

	params := KeyParams{ChatID: -100, UserID: 42, ProviderName: "a", Model: "m", PolicyFingerprint: "pf"}
	if _, ok := writer.Get(ctx, params); ok {
		t.Fatal("expected miss on empty cache")
	}

	_, err = writer.GetOrCompute(ctx, params, time.Hour, func(context.Context) (*domain.EvaluationResult, error) {
		return &domain.EvaluationResult{CompositeRisk: 0.25, Verdict: domain.VerdictApprove}, nil
	})
	if err != nil {
		t.Fatalf("GetOrCompute: %v", err)
	}

	// L1 hit
	if res, ok := writer.Get(ctx, params); !ok || !res.FromCache || res.CompositeRisk != 0.25 {
		t.Fatalf("expected L1 hit, got ok=%v res=%+v", ok, res)
	}

	// Fresh cache instance -> L2 hit and promotion to L1
	reader := NewDecisionCache(db.Cache, config.CacheKeyUserGroup, 10, nil)
	reader.nowFn = func() time.Time { return now }
	if res, ok := reader.Get(ctx, params); !ok || !res.FromCache {
		t.Fatalf("expected L2 hit, got ok=%v res=%+v", ok, res)
	}
	if res, ok := reader.getL1(reader.BuildKey(params), now); !ok || res.CompositeRisk != 0.25 {
		t.Fatalf("expected L2 hit promoted into L1, got ok=%v res=%+v", ok, res)
	}

	// Expired -> miss
	now = now.Add(2 * time.Hour)
	if _, ok := reader.Get(ctx, params); ok {
		t.Fatal("expected miss after expiry")
	}
}
