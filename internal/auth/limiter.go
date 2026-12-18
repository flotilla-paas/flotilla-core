package auth

import (
	"sync"
	"time"
)

type rateEntry struct {
	count int
	reset time.Time
}

type rateLimiter struct {
	mu        sync.Mutex
	entries   map[string]rateEntry
	max       int
	window    time.Duration
	now       func() time.Time
	lastSweep time.Time
}

func newRateLimiter(max int, window time.Duration, now func() time.Time) *rateLimiter {
	return &rateLimiter{entries: make(map[string]rateEntry), max: max, window: window, now: now}
}

func (l *rateLimiter) attempt(key string) bool {
	if l.max <= 0 || l.window <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.lastSweep.IsZero() || !now.Before(l.lastSweep.Add(l.window)) {
		for k, entry := range l.entries {
			if !now.Before(entry.reset) {
				delete(l.entries, k)
			}
		}
		l.lastSweep = now
	}
	entry, ok := l.entries[key]
	if !ok || !now.Before(entry.reset) {
		entry = rateEntry{reset: now.Add(l.window)}
	}
	if entry.count >= l.max {
		l.entries[key] = entry
		return false
	}
	entry.count++
	l.entries[key] = entry
	return true
}

func (l *rateLimiter) blocked(key string) bool {
	if l.max <= 0 || l.window <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[key]
	if !ok || !l.now().Before(entry.reset) {
		return false
	}
	return entry.count >= l.max
}

func (l *rateLimiter) reset(key string) {
	if l.max <= 0 || l.window <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}
