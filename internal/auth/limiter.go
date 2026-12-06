package auth

// limiter.go: the login attempt limit: 5 failures a minute per name and per client address, then
// 429 until the window ends. Guessing a password through the UI hits this, not argon2 on the CPU.

import (
	"sync"
	"time"
)

const (
	loginWindow   = time.Minute
	loginAttempts = 5
	// limiterMax is how many keys are remembered; on overflow the stale ones are dropped.
	limiterMax = 10_000
)

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

// allowed reports whether another attempt with keys is allowed.
func (l *limiter) allowed(now time.Time, keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if len(l.recent(k, now)) >= loginAttempts {
			return false
		}
	}
	return true
}

// fail records a failed attempt with these keys.
func (l *limiter) fail(now time.Time, keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.hits) > limiterMax {
		for k := range l.hits {
			if len(l.recent(k, now)) == 0 {
				delete(l.hits, k)
			}
		}
	}
	for _, k := range keys {
		l.hits[k] = append(l.recent(k, now), now)
	}
}

// reset: a successful login resets the name's counter (not the address's: someone could have
// tried other people's names from one address).
func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, key)
}

// recent returns the key's attempts within the window (under mu).
func (l *limiter) recent(key string, now time.Time) []time.Time {
	hs := l.hits[key]
	i := 0
	for i < len(hs) && now.Sub(hs[i]) >= loginWindow {
		i++
	}
	if i == len(hs) {
		delete(l.hits, key)
		return nil
	}
	hs = hs[i:]
	l.hits[key] = hs
	return hs
}
