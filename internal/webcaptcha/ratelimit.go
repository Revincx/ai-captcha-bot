package webcaptcha

import (
	"sync"
	"time"
)

type windowEntry struct {
	count   int
	resetAt time.Time
}

// ipRateLimiter enforces a fixed-window per-IP request limit with lazy cleanup.
type ipRateLimiter struct {
	mu          sync.Mutex
	limit       int
	window      time.Duration
	entries     map[string]*windowEntry
	lastCleanup time.Time
}

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	if limit <= 0 {
		limit = 30
	}
	if window <= 0 {
		window = time.Minute
	}
	return &ipRateLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string]*windowEntry),
	}
}

func (l *ipRateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastCleanup) > l.window*2 || len(l.entries) > 4096 {
		for k, e := range l.entries {
			if !now.Before(e.resetAt) {
				delete(l.entries, k)
			}
		}
		l.lastCleanup = now
	}

	e, ok := l.entries[key]
	if !ok || !now.Before(e.resetAt) {
		l.entries[key] = &windowEntry{count: 1, resetAt: now.Add(l.window)}
		return true
	}
	if e.count >= l.limit {
		return false
	}
	e.count++
	return true
}

type attemptEntry struct {
	count     int
	expiresAt time.Time
}

// attemptTracker counts failed Turnstile attempts per challenge external_ref.
type attemptTracker struct {
	mu          sync.Mutex
	entries     map[string]*attemptEntry
	lastCleanup time.Time
}

func newAttemptTracker() *attemptTracker {
	return &attemptTracker{
		entries: make(map[string]*attemptEntry),
	}
}

func (t *attemptTracker) cleanupLocked(now time.Time) {
	if now.Sub(t.lastCleanup) < 2*time.Minute && len(t.entries) < 4096 {
		return
	}
	for k, e := range t.entries {
		if !now.Before(e.expiresAt) {
			delete(t.entries, k)
		}
	}
	t.lastCleanup = now
}

func (t *attemptTracker) count(ref string, now time.Time) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cleanupLocked(now)
	e, ok := t.entries[ref]
	if !ok || !now.Before(e.expiresAt) {
		return 0
	}
	return e.count
}

func (t *attemptTracker) increment(ref string, ttl time.Duration, now time.Time) int {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cleanupLocked(now)
	e, ok := t.entries[ref]
	if !ok || !now.Before(e.expiresAt) {
		t.entries[ref] = &attemptEntry{count: 1, expiresAt: now.Add(ttl)}
		return 1
	}
	e.count++
	if exp := now.Add(ttl); exp.After(e.expiresAt) {
		e.expiresAt = exp
	}
	return e.count
}

func (t *attemptTracker) clear(ref string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, ref)
}

type verifyRefMutex struct {
	mu   sync.Mutex
	refs int
}

// verifyKeyedMutex provides per-pending mutual exclusion with reference-counted cleanup.
type verifyKeyedMutex struct {
	mu      sync.Mutex
	entries map[string]*verifyRefMutex
}

func (m *verifyKeyedMutex) Lock(key string) func() {
	m.mu.Lock()
	if m.entries == nil {
		m.entries = make(map[string]*verifyRefMutex)
	}
	entry, ok := m.entries[key]
	if !ok {
		entry = &verifyRefMutex{}
		m.entries[key] = entry
	}
	entry.refs++
	m.mu.Unlock()

	entry.mu.Lock()

	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			m.mu.Lock()
			entry.refs--
			if entry.refs == 0 {
				delete(m.entries, key)
			}
			m.mu.Unlock()
		})
	}
}
