package bot

import "sync"

type refMutex struct {
	mu   sync.Mutex
	refs int
}

// keyedMutex provides per-key mutual exclusion with automatic reference-counted cleanup
// so the internal map does not grow unboundedly over long bot lifetimes.
// Its zero value is ready for immediate use.
type keyedMutex[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*refMutex
}

// Lock acquires the mutex associated with key and returns an idempotent unlock function.
func (m *keyedMutex[K]) Lock(key K) func() {
	m.mu.Lock()
	if m.entries == nil {
		m.entries = make(map[K]*refMutex)
	}
	entry, ok := m.entries[key]
	if !ok {
		entry = &refMutex{}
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

func (m *keyedMutex[K]) len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

// inFlightGate provides a non-blocking per-key concurrency gate so burst duplicate
// updates for the same user are deduplicated immediately instead of queueing.
// Its zero value is ready for immediate use.
type inFlightGate[K comparable] struct {
	mu     sync.Mutex
	active map[K]struct{}
}

// TryAcquire claims ownership of key if it is not currently in flight.
// The returned release function is idempotent.
func (g *inFlightGate[K]) TryAcquire(key K) (func(), bool) {
	g.mu.Lock()
	if g.active == nil {
		g.active = make(map[K]struct{})
	}
	if _, exists := g.active[key]; exists {
		g.mu.Unlock()
		return nil, false
	}
	g.active[key] = struct{}{}
	g.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			delete(g.active, key)
			g.mu.Unlock()
		})
	}, true
}
