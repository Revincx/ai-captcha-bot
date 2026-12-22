package bot

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

func TestKeyedMutex_SerializesAndCleansUp(t *testing.T) {
	var km keyedMutex[string]
	var active atomic.Int32
	var maxActive atomic.Int32

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock := km.Lock("same")
			defer unlock()
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			active.Add(-1)
		}()
	}
	wg.Wait()

	if maxActive.Load() != 1 {
		t.Fatalf("expected mutual exclusion (maxActive=1), got %d", maxActive.Load())
	}
	if km.len() != 0 {
		t.Fatalf("expected internal map cleaned to 0 entries, got %d", km.len())
	}

	// Double unlock must be safe and idempotent.
	unlock := km.Lock("dup")
	unlock()
	unlock()
	if km.len() != 0 {
		t.Fatalf("expected 0 entries after double unlock, got %d", km.len())
	}
}

func TestInFlightGate_DeduplicatesWithoutBlocking(t *testing.T) {
	var gate inFlightGate[chatUserKey]
	key := chatUserKey{chatID: -1001, userID: 42}

	var winners atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	releaseReady := make(chan struct{})
	var winnerRelease func()

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rel, ok := gate.TryAcquire(key)
			if ok {
				winners.Add(1)
				winnerRelease = rel
				close(releaseReady)
			}
		}()
	}
	close(start)
	wg.Wait()

	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 winner, got %d", winners.Load())
	}
	<-releaseReady
	// Calling release twice is safe and allows re-acquisition.
	winnerRelease()
	winnerRelease()

	rel2, ok := gate.TryAcquire(key)
	if !ok {
		t.Fatal("expected key to be acquirable after release")
	}
	rel2()
}

func testRateLimitCfg(enabled bool, window, cooldown, rejectCooldown, banDur time.Duration, maxAttempts, maxAI int) config.RateLimitConfig {
	return config.RateLimitConfig{
		Enabled:          &enabled,
		Window:           window,
		MaxAttempts:      &maxAttempts,
		Cooldown:         &cooldown,
		RejectCooldown:   &rejectCooldown,
		BanDuration:      &banDur,
		MaxAIEvaluations: &maxAI,
	}
}

func TestUserRateLimiter_CooldownTempBanAndReset(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	rl := newUserRateLimiter(testRateLimitCfg(true, 10*time.Minute, 20*time.Second, 5*time.Minute, time.Hour, 3, 2))
	rl.nowFn = func() time.Time { return now }

	// Attempt 1: allowed
	d := rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitAllow || d.Attempts != 1 {
		t.Fatalf("attempt 1 expected allow, got %+v", d)
	}

	// Attempt 2 within cooldown (5s later): cooldown
	now = now.Add(5 * time.Second)
	d = rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitCooldown || d.Reason != "cooldown" || d.Attempts != 2 {
		t.Fatalf("attempt 2 expected cooldown, got %+v", d)
	}

	// Attempt 3 after cooldown (30s later): allowed, then rejected -> reject_cooldown
	now = now.Add(30 * time.Second)
	d = rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitAllow || d.Attempts != 3 {
		t.Fatalf("attempt 3 expected allow, got %+v", d)
	}
	rl.RecordRejection(-1001, 10)

	// Attempt 4 exceeds max_attempts (3) -> TempBanNow
	now = now.Add(time.Minute)
	d = rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitTempBanNow || d.Reason != "max_attempts_exceeded" || !d.Until.Equal(now.Add(time.Hour)) {
		t.Fatalf("attempt 4 expected temp_ban_now for 1h, got %+v", d)
	}

	// Attempt 5 during ban -> AlreadyBanned
	now = now.Add(10 * time.Minute)
	d = rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitAlreadyBanned {
		t.Fatalf("attempt 5 expected already_banned, got %+v", d)
	}

	// After ban expires: fresh slate (allowed, attempt=1)
	now = now.Add(time.Hour)
	d = rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitAllow || d.Attempts != 1 {
		t.Fatalf("post-ban attempt expected allow/1, got %+v", d)
	}

	// Rejection cooldown blocks next attempt even after normal cooldown passes.
	rl.RecordRejection(-1001, 10)
	now = now.Add(time.Minute)
	d = rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitCooldown || d.Reason != "reject_cooldown" {
		t.Fatalf("expected reject_cooldown, got %+v", d)
	}

	// Reset clears state immediately.
	rl.Reset(-1001, 10)
	d = rl.CheckAndRecordAttempt(-1001, 10)
	if d.Action != rateLimitAllow || d.Attempts != 1 {
		t.Fatalf("post-reset attempt expected allow/1, got %+v", d)
	}
}

func TestUserRateLimiter_WindowExpiryAICapAndDisabled(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	rl := newUserRateLimiter(testRateLimitCfg(true, 10*time.Minute, 10*time.Second, 5*time.Minute, time.Hour, 2, 2))
	rl.nowFn = func() time.Time { return now }

	if !rl.AllowAIEvaluation(-1001, 99) || !rl.AllowAIEvaluation(-1001, 99) {
		t.Fatal("first 2 AI evaluations must be allowed")
	}
	if rl.AllowAIEvaluation(-1001, 99) {
		t.Fatal("3rd AI evaluation inside window must be blocked")
	}
	now = now.Add(11 * time.Minute)
	if !rl.AllowAIEvaluation(-1001, 99) {
		t.Fatal("AI evaluation after window expiry must be allowed")
	}

	// Trigger lazy cleanup on idle entry.
	now = now.Add(30 * time.Minute)
	_ = rl.CheckAndRecordAttempt(-1002, 1)
	rl.mu.Lock()
	if _, exists := rl.entries[chatUserKey{chatID: -1001, userID: 99}]; exists {
		rl.mu.Unlock()
		t.Fatal("expected idle entry evicted by lazy cleanup")
	}
	rl.mu.Unlock()

	// Disabled limiter always allows.
	disabled := newUserRateLimiter(testRateLimitCfg(false, 10*time.Minute, time.Minute, time.Minute, time.Hour, 1, 1))
	for i := 0; i < 5; i++ {
		if d := disabled.CheckAndRecordAttempt(-1, 1); d.Action != rateLimitAllow {
			t.Fatalf("disabled limiter blocked attempt %d: %+v", i, d)
		}
		if !disabled.AllowAIEvaluation(-1, 1) {
			t.Fatal("disabled limiter blocked AI evaluation")
		}
	}
}
