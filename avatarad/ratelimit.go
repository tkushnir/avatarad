package main

import (
	"sync"
	"time"
)

type tokenBucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newTokenBucket(rps int) *tokenBucket {
	if rps <= 0 {
		return &tokenBucket{}
	}

	r := float64(rps)

	return &tokenBucket{
		rate:   r,
		burst:  r,
		tokens: r,
		last:   time.Now(),
	}
}

func (tb *tokenBucket) configure(rps int, now time.Time) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	tb.configureLocked(rps, now)
}

func (tb *tokenBucket) allow(now time.Time) bool {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	return tb.allowLocked(now)
}

func (tb *tokenBucket) allowAtRate(rps int, now time.Time) bool {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	tb.configureLocked(rps, now)

	return tb.allowLocked(now)
}

func (tb *tokenBucket) reset() {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	tb.tokens = tb.burst
	tb.last = time.Time{}
}

func (tb *tokenBucket) configureLocked(rps int, now time.Time) {
	if rps <= 0 {
		tb.rate = 0
		tb.burst = 0
		tb.tokens = 0
		tb.last = now

		return
	}

	r := float64(rps)
	if tb.rate == r && tb.burst == r && !tb.last.IsZero() {
		return
	}

	tb.rate = r
	tb.burst = r
	tb.tokens = r
	tb.last = now
}

func (tb *tokenBucket) allowLocked(now time.Time) bool {
	if tb.rate <= 0 {
		return true
	}

	if tb.last.IsZero() {
		tb.tokens = tb.burst
		tb.last = now
	} else if elapsed := now.Sub(tb.last).Seconds(); elapsed > 0 {
		tb.tokens = min(tb.burst, tb.tokens+elapsed*tb.rate)
		tb.last = now
	}

	if tb.tokens < 1 {
		return false
	}

	tb.tokens--

	return true
}
