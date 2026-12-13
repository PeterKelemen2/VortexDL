package auth

import (
	"sync"
	"time"
)

// Limiter is a set of token buckets keyed by a string (normally the client
// IP), for "N requests per period" limits. A disabled Limiter allows
// everything (RATE_LIMIT_ENABLED=false, used in tests).
type Limiter struct {
	perSecond float64 // tokens added per second
	burst     float64 // bucket size
	enabled   bool

	mu      sync.Mutex
	buckets map[string]*bucket
}

// bucket holds the tokens it had at last, when it was last used.
type bucket struct {
	tokens float64
	last   time.Time
}

// pruneAbove is the map size at which Allow drops idle buckets, so the
// memory a flood of distinct keys can take stays bounded.
const pruneAbove = 10_000

// NewLimiter allows count requests per period per key, with bursts of up to count.
func NewLimiter(count int, per time.Duration, enabled bool) *Limiter {
	return &Limiter{
		perSecond: float64(count) / per.Seconds(),
		burst:     float64(count),
		enabled:   enabled,
		buckets:   map[string]*bucket{},
	}
}

// Allow takes one token for key. If none is left it returns false and how
// long until one is.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	if l == nil || !l.enabled {
		return true, 0
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > pruneAbove {
		l.pruneLocked(now)
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+max(0, now.Sub(b.last).Seconds())*l.perSecond)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / l.perSecond * float64(time.Second))
}

// Prune drops buckets that have refilled completely, which hold no state.
func (l *Limiter) Prune() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(time.Now())
}

func (l *Limiter) pruneLocked(now time.Time) {
	full := time.Duration(l.burst / l.perSecond * float64(time.Second))
	for k, b := range l.buckets {
		if now.Sub(b.last) > full {
			delete(l.buckets, k)
		}
	}
}

// Backoff slows down repeated failures for one key (an account name).
// After FreeFailures failures in a row, each further failure doubles the
// wait, from Base up to Max. There is never a hard lockout, so an attacker
// can delay an account but not lock its owner out for good. A success or
// ResetAfter without failures clears the count.
type Backoff struct {
	FreeFailures int
	Base, Max    time.Duration
	ResetAfter   time.Duration
	now          func() time.Time

	mu    sync.Mutex
	state map[string]*backoffState
}

type backoffState struct {
	failures    int
	lastFailure time.Time
	until       time.Time
}

// NewBackoff returns the login backoff: 3 free failures, then 1 s, 2 s, 4 s,
// … up to 15 minutes, forgotten after an hour without failures.
func NewBackoff() *Backoff {
	return &Backoff{FreeFailures: 3, Base: time.Second, Max: 15 * time.Minute, ResetAfter: time.Hour,
		now: time.Now, state: map[string]*backoffState{}}
}

// Wait returns how long key must wait before the next attempt (0 if it may try now).
func (b *Backoff) Wait(key string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.state[key]
	if !ok {
		return 0
	}
	now := b.now()
	if now.Sub(s.lastFailure) > b.ResetAfter {
		delete(b.state, key)
		return 0
	}
	if d := s.until.Sub(now); d > 0 {
		return d
	}
	return 0
}

// Fail records a failure for key.
func (b *Backoff) Fail(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	s, ok := b.state[key]
	if !ok || now.Sub(s.lastFailure) > b.ResetAfter {
		s = &backoffState{}
		b.state[key] = s
	}
	s.failures++
	s.lastFailure = now
	if over := s.failures - b.FreeFailures; over > 0 {
		d := b.Base << min(over-1, 30)
		if d > b.Max || d <= 0 {
			d = b.Max
		}
		s.until = now.Add(d)
	}
}

// Reset forgets key's failures.
func (b *Backoff) Reset(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.state, key)
}

// Prune forgets keys without a failure for ResetAfter.
func (b *Backoff) Prune() {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for k, s := range b.state {
		if now.Sub(s.lastFailure) > b.ResetAfter {
			delete(b.state, k)
		}
	}
}
