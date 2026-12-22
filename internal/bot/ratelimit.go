package bot

import (
	"sync"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

type rateLimitAction int

const (
	rateLimitAllow rateLimitAction = iota
	rateLimitCooldown
	rateLimitTempBanNow
	rateLimitAlreadyBanned
)

type rateLimitDecision struct {
	Action   rateLimitAction
	Until    time.Time
	Attempts int
	Reason   string
}

type userRateState struct {
	attempts      []time.Time
	aiEvals       []time.Time
	lastAttemptAt time.Time
	rejectUntil   time.Time
	bannedUntil   time.Time
	lastSeenAt    time.Time
}

// userRateLimiter enforces per-(chat_id, user_id) sliding-window attempt limits,
// short/rejection cooldowns, temporary ban tracking, and separate uncached AI evaluation caps.
type userRateLimiter struct {
	enabled          bool
	window           time.Duration
	cooldown         time.Duration
	rejectCooldown   time.Duration
	banDuration      time.Duration
	maxAttempts      int
	maxAIEvaluations int

	mu          sync.Mutex
	entries     map[chatUserKey]*userRateState
	lastCleanup time.Time
	nowFn       func() time.Time
}

func newUserRateLimiter(cfg config.RateLimitConfig) *userRateLimiter {
	window := cfg.Window
	if window <= 0 {
		window = config.DefaultRateLimitWindow
	}
	maxAttempts := cfg.EffectiveMaxAttempts()
	if maxAttempts <= 0 {
		maxAttempts = config.DefaultRateLimitMaxAttempts
	}
	cooldown := cfg.EffectiveCooldown()
	if cooldown < 0 {
		cooldown = 0
	}
	rejectCooldown := cfg.EffectiveRejectCooldown()
	if rejectCooldown < 0 {
		rejectCooldown = 0
	}
	banDuration := cfg.EffectiveBanDuration()
	if banDuration < 0 {
		banDuration = 0
	}
	maxAIEvals := cfg.EffectiveMaxAIEvaluations()
	if maxAIEvals < 0 {
		maxAIEvals = 0
	}
	return &userRateLimiter{
		enabled:          cfg.IsEnabled(),
		window:           window,
		cooldown:         cooldown,
		rejectCooldown:   rejectCooldown,
		banDuration:      banDuration,
		maxAttempts:      maxAttempts,
		maxAIEvaluations: maxAIEvals,
		entries:          make(map[chatUserKey]*userRateState),
		nowFn:            func() time.Time { return time.Now().UTC() },
	}
}

func (l *userRateLimiter) Enabled() bool {
	return l != nil && l.enabled
}

func (l *userRateLimiter) BanDuration() time.Duration {
	if l == nil {
		return 0
	}
	return l.banDuration
}

func (l *userRateLimiter) now() time.Time {
	if l != nil && l.nowFn != nil {
		return l.nowFn()
	}
	return time.Now().UTC()
}

func (l *userRateLimiter) CheckAndRecordAttempt(chatID, userID int64) rateLimitDecision {
	if !l.Enabled() {
		return rateLimitDecision{Action: rateLimitAllow}
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.maybeCleanupLocked(now)

	key := chatUserKey{chatID: chatID, userID: userID}
	st := l.entries[key]
	if st == nil {
		st = &userRateState{}
		l.entries[key] = st
	}
	st.attempts = pruneTimestamps(st.attempts, cutoff)
	st.lastSeenAt = now

	if now.Before(st.bannedUntil) {
		return rateLimitDecision{
			Action:   rateLimitAlreadyBanned,
			Until:    st.bannedUntil,
			Attempts: len(st.attempts),
			Reason:   "temp_banned",
		}
	}

	st.attempts = append(st.attempts, now)
	attemptCount := len(st.attempts)

	if attemptCount > l.maxAttempts {
		blockDur := l.banDuration
		if blockDur <= 0 {
			blockDur = l.window
		}
		until := now.Add(blockDur)
		st.bannedUntil = until
		// Reset counters so the user starts fresh after the temporary ban expires.
		st.attempts = nil
		st.aiEvals = nil
		st.lastAttemptAt = now
		return rateLimitDecision{
			Action:   rateLimitTempBanNow,
			Until:    until,
			Attempts: attemptCount,
			Reason:   "max_attempts_exceeded",
		}
	}

	if now.Before(st.rejectUntil) {
		st.lastAttemptAt = now
		return rateLimitDecision{
			Action:   rateLimitCooldown,
			Until:    st.rejectUntil,
			Attempts: attemptCount,
			Reason:   "reject_cooldown",
		}
	}

	if l.cooldown > 0 && !st.lastAttemptAt.IsZero() && now.Sub(st.lastAttemptAt) < l.cooldown {
		until := st.lastAttemptAt.Add(l.cooldown)
		st.lastAttemptAt = now
		return rateLimitDecision{
			Action:   rateLimitCooldown,
			Until:    until,
			Attempts: attemptCount,
			Reason:   "cooldown",
		}
	}

	st.lastAttemptAt = now
	return rateLimitDecision{
		Action:   rateLimitAllow,
		Attempts: attemptCount,
	}
}

func (l *userRateLimiter) AllowAIEvaluation(chatID, userID int64) bool {
	if !l.Enabled() || l.maxAIEvaluations <= 0 {
		return true
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.maybeCleanupLocked(now)

	key := chatUserKey{chatID: chatID, userID: userID}
	st := l.entries[key]
	if st == nil {
		st = &userRateState{}
		l.entries[key] = st
	}
	st.aiEvals = pruneTimestamps(st.aiEvals, cutoff)
	st.lastSeenAt = now
	if len(st.aiEvals) >= l.maxAIEvaluations {
		return false
	}
	st.aiEvals = append(st.aiEvals, now)
	return true
}

func (l *userRateLimiter) RecordRejection(chatID, userID int64) {
	if !l.Enabled() || l.rejectCooldown <= 0 {
		return
	}
	now := l.now()
	until := now.Add(l.rejectCooldown)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.maybeCleanupLocked(now)

	key := chatUserKey{chatID: chatID, userID: userID}
	st := l.entries[key]
	if st == nil {
		st = &userRateState{}
		l.entries[key] = st
	}
	st.lastSeenAt = now
	if until.After(st.rejectUntil) {
		st.rejectUntil = until
	}
}

func (l *userRateLimiter) Reset(chatID, userID int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.entries, chatUserKey{chatID: chatID, userID: userID})
	l.mu.Unlock()
}

func (l *userRateLimiter) ResetChat(chatID int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	for k := range l.entries {
		if k.chatID == chatID {
			delete(l.entries, k)
		}
	}
	l.mu.Unlock()
}

func (l *userRateLimiter) maybeCleanupLocked(now time.Time) {
	if len(l.entries) == 0 {
		return
	}
	if !l.lastCleanup.IsZero() && now.Sub(l.lastCleanup) < l.window && len(l.entries) <= 4096 {
		return
	}
	l.lastCleanup = now
	cutoff := now.Add(-l.window)
	idleCutoff := now.Add(-l.window - l.cooldown - l.rejectCooldown)
	for k, st := range l.entries {
		st.attempts = pruneTimestamps(st.attempts, cutoff)
		st.aiEvals = pruneTimestamps(st.aiEvals, cutoff)
		if len(st.attempts) == 0 &&
			len(st.aiEvals) == 0 &&
			!now.Before(st.bannedUntil) &&
			!now.Before(st.rejectUntil) &&
			st.lastSeenAt.Before(idleCutoff) {
			delete(l.entries, k)
		}
	}
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	if len(ts) == 0 {
		return nil
	}
	idx := 0
	for idx < len(ts) && ts[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	if idx == len(ts) {
		return nil
	}
	return append(ts[:0], ts[idx:]...)
}
