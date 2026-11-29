// Package resilience contains the boring parts that make an agent survivable:
// bounded retries, circuit breakers, idempotency keys and hard timeouts.
package resilience

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"time"
)

type Retry struct {
	Attempts int
	Base     time.Duration
	Max      time.Duration
	Jitter   bool
}

func DefaultRetry() Retry {
	return Retry{Attempts: 3, Base: 50 * time.Millisecond, Max: 2 * time.Second, Jitter: true}
}

// Do calls fn until it succeeds or the attempt budget is exhausted. The
// context is checked between attempts so a kill switch still wins.
func (r Retry) Do(ctx context.Context, fn func(attempt int) error) error {
	attempts := r.Attempts
	if attempts < 1 {
		attempts = 1
	}
	var last error
	for i := 1; i <= attempts; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		last = fn(i)
		if last == nil {
			return nil
		}
		if i == attempts {
			break
		}
		delay := r.Base * time.Duration(1<<(i-1))
		if delay < 0 {
			delay = 0
		}
		if delay > r.Max {
			delay = r.Max
		}
		if delay < 0 {
			delay = 0
		}
		if r.Jitter && delay > 0 {
			delay += time.Duration(rand.Int63n(int64(delay/2) + 1))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return fmt.Errorf("failed after %d attempts: %w", attempts, last)
}

// Breaker stops hammering a dependency that is clearly down.
type Breaker struct {
	mu        sync.Mutex
	Threshold int
	Reset     time.Duration
	failures  int
	openedAt  time.Time
}

func NewBreaker(threshold int, reset time.Duration) *Breaker {
	if threshold < 1 {
		threshold = 5
	}
	return &Breaker{Threshold: threshold, Reset: reset}
}

func (b *Breaker) Allow() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openedAt.IsZero() {
		if time.Since(b.openedAt) < b.Reset {
			return errors.New("circuit breaker open")
		}
		b.openedAt = time.Time{}
		b.failures = 0
	}
	return nil
}

func (b *Breaker) Record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		b.failures = 0
		return
	}
	b.failures++
	if b.failures >= b.Threshold {
		b.openedAt = time.Now()
	}
}

func (b *Breaker) State() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openedAt.IsZero() && time.Since(b.openedAt) < b.Reset {
		return "open"
	}
	if b.failures > 0 {
		return "half-open"
	}
	return "closed"
}

// Idempotency prevents the same logical write being applied twice after a
// retry or a resumed checkpoint.
type Idempotency struct {
	mu   sync.Mutex
	seen map[string]bool
}

func NewIdempotency() *Idempotency { return &Idempotency{seen: map[string]bool{}} }

// Once returns true only for the first caller with this key.
func (i *Idempotency) Once(key string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.seen[key] {
		return false
	}
	i.seen[key] = true
	return true
}

func (i *Idempotency) Count() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.seen)
}

// Timeout runs fn with a deadline derived from ctx.
func Timeout(ctx context.Context, d time.Duration, fn func(context.Context) error) error {
	c, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return fn(c)
}
