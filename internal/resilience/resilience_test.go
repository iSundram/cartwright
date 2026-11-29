package resilience

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Retry defaults and bounded attempts
// ---------------------------------------------------------------------------

func TestDefaultRetryValues(t *testing.T) {
	r := DefaultRetry()
	if r.Attempts != 3 || r.Base != 50*time.Millisecond || r.Max != 2*time.Second || !r.Jitter {
		t.Fatalf("unexpected defaults: %+v", r)
	}
}

func TestRetrySucceedsOnFirstAttempt(t *testing.T) {
	r := Retry{Attempts: 5, Base: time.Millisecond, Max: time.Millisecond}
	var calls []int
	start := time.Now()
	err := r.Do(context.Background(), func(attempt int) error {
		calls = append(calls, attempt)
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflectIntsEqual(calls, []int{1}) {
		t.Fatalf("calls %v, want [1]", calls)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("successful first attempt should not sleep")
	}
}

func reflectIntsEqual(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRetryAttemptNumbersAreSequentialAndBounded(t *testing.T) {
	for _, attempts := range []int{1, 2, 3, 7} {
		t.Run(fmt.Sprint(attempts), func(t *testing.T) {
			r := Retry{Attempts: attempts, Base: time.Microsecond, Max: time.Microsecond}
			var calls []int
			err := r.Do(context.Background(), func(attempt int) error {
				calls = append(calls, attempt)
				return errors.New("nope")
			})
			if err == nil {
				t.Fatal("failure not reported")
			}
			if len(calls) != attempts {
				t.Fatalf("got %d calls, want %d: %v", len(calls), attempts, calls)
			}
			for i, got := range calls {
				if got != i+1 {
					t.Fatalf("attempt %d was %d", i+1, got)
				}
			}
		})
	}
}

func TestRetryNonPositiveAttemptsMeansOne(t *testing.T) {
	for _, attempts := range []int{0, -1, -100} {
		r := Retry{Attempts: attempts, Base: time.Microsecond, Max: time.Microsecond}
		var count atomic.Int64
		err := r.Do(context.Background(), func(int) error {
			count.Add(1)
			return errors.New("boom")
		})
		if err == nil || count.Load() != 1 {
			t.Fatalf("attempts=%d: count=%d err=%v", attempts, count.Load(), err)
		}
	}
}

func TestRetrySucceedsAfterFailures(t *testing.T) {
	r := Retry{Attempts: 4, Base: time.Microsecond, Max: time.Microsecond}
	var calls []int
	err := r.Do(context.Background(), func(attempt int) error {
		calls = append(calls, attempt)
		if attempt < 3 {
			return errors.New("transient")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retry did not recover: %v", err)
	}
	if !reflectIntsEqual(calls, []int{1, 2, 3}) {
		t.Fatalf("calls %v", calls)
	}
}

func TestRetryErrorWrapsLastFailure(t *testing.T) {
	sentinel := errors.New("sentinel failure")
	r := Retry{Attempts: 2, Base: time.Microsecond, Max: time.Microsecond}
	err := r.Do(context.Background(), func(int) error { return sentinel })
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("last error not wrapped: %v", err)
	}
	if !strings.Contains(err.Error(), "failed after 2 attempts") {
		t.Fatalf("unhelpful error: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Retry and context
// ---------------------------------------------------------------------------

func TestRetryCancelledBeforeStartDoesNotCallFn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var called atomic.Bool
	err := DefaultRetry().Do(ctx, func(int) error {
		called.Store(true)
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if called.Load() {
		t.Fatal("fn was called despite cancelled context")
	}
}

func TestRetryDeadlineBeforeStartDoesNotCallFn(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	var called atomic.Bool
	err := DefaultRetry().Do(ctx, func(int) error {
		called.Store(true)
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if called.Load() {
		t.Fatal("fn called after deadline")
	}
}

func TestRetryCancellationDuringBackoffStopsImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := Retry{Attempts: 10, Base: time.Hour, Max: time.Hour}
	var calls atomic.Int64
	start := time.Now()
	err := r.Do(ctx, func(int) error {
		calls.Add(1)
		cancel()
		return errors.New("fail")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("fn called %d times after cancellation during backoff", calls.Load())
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("cancellation did not interrupt the backoff (elapsed %v)", elapsed)
	}
}

func TestRetryCancellationBetweenAttempts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := Retry{Attempts: 5, Base: 10 * time.Millisecond, Max: 10 * time.Millisecond}
	var calls atomic.Int64
	err := r.Do(ctx, func(attempt int) error {
		if calls.Add(1) == 2 {
			cancel()
		}
		return errors.New("fail")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls %d, want 2", calls.Load())
	}
}

// ---------------------------------------------------------------------------
// Retry backoff
// ---------------------------------------------------------------------------

func TestRetryBackoffDelayGrows(t *testing.T) {
	// No jitter so the timing is deterministic.
	r := Retry{Attempts: 3, Base: 20 * time.Millisecond, Max: time.Second}
	start := time.Now()
	_ = r.Do(context.Background(), func(int) error { return errors.New("fail") })
	elapsed := time.Since(start)
	if elapsed < 45*time.Millisecond {
		t.Fatalf("backoff too short: %v (want >= 45ms for 20ms + 40ms)", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("backoff unexpectedly long: %v", elapsed)
	}
}

func TestRetryBackoffRespectsMax(t *testing.T) {
	r := Retry{Attempts: 3, Base: 300 * time.Millisecond, Max: 2 * time.Millisecond}
	start := time.Now()
	_ = r.Do(context.Background(), func(int) error { return errors.New("fail") })
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("Max did not cap the backoff: %v", elapsed)
	}
}

func TestRetryZeroBaseWithJitterDoesNotPanic(t *testing.T) {
	r := Retry{Attempts: 3, Base: 0, Max: 0, Jitter: true}
	var calls atomic.Int64
	if err := r.Do(context.Background(), func(int) error {
		calls.Add(1)
		return errors.New("fail")
	}); err == nil {
		t.Fatal("expected failure")
	}
	if calls.Load() != 3 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestRetryNegativeBaseWithJitterPanicsToday(t *testing.T) {
	// BUG (resilience.go:49): rand.Int63n receives a negative argument when
	// Base (or Max) is negative, causing a panic instead of a bounded retry.
	// The recover below documents the current behaviour; a fix should make
	// Do return an error and this guard should then be updated.
	defer func() {
		if recover() == nil {
			t.Fatal("expected the documented panic for negative backoff")
		}
	}()
	r := Retry{Attempts: 2, Base: -10 * time.Millisecond, Max: time.Second, Jitter: true}
	_ = r.Do(context.Background(), func(int) error { return errors.New("fail") })
}

// ---------------------------------------------------------------------------
// Breaker
// ---------------------------------------------------------------------------

func TestNewBreakerDefaultsAndInitialState(t *testing.T) {
	for _, threshold := range []int{0, -3, 1, 4} {
		b := NewBreaker(threshold, time.Hour)
		if b.State() != "closed" {
			t.Fatalf("threshold %d: initial state %q", threshold, b.State())
		}
		if err := b.Allow(); err != nil {
			t.Fatalf("threshold %d: fresh breaker denied: %v", threshold, err)
		}
	}
	if got := NewBreaker(0, time.Hour).Threshold; got != 5 {
		t.Fatalf("invalid threshold should become 5, got %d", got)
	}
	if got := NewBreaker(-3, time.Hour).Threshold; got != 5 {
		t.Fatalf("negative threshold should become 5, got %d", got)
	}
	if got := NewBreaker(4, time.Hour).Threshold; got != 4 {
		t.Fatalf("valid threshold changed: %d", got)
	}
}

func TestBreakerOpensAtThreshold(t *testing.T) {
	b := NewBreaker(3, time.Hour)
	errFail := errors.New("dependency down")
	for i := 1; i <= 2; i++ {
		b.Record(errFail)
		if b.State() != "half-open" {
			t.Fatalf("after %d failures state=%q", i, b.State())
		}
		if err := b.Allow(); err != nil {
			t.Fatalf("breaker opened early at %d failures: %v", i, err)
		}
	}
	b.Record(errFail)
	if b.State() != "open" {
		t.Fatalf("state after threshold: %q", b.State())
	}
	if err := b.Allow(); err == nil || !strings.Contains(err.Error(), "circuit breaker open") {
		t.Fatalf("open breaker allowed a call: %v", err)
	}
}

func TestBreakerSuccessResetsFailureCount(t *testing.T) {
	b := NewBreaker(2, time.Hour)
	b.Record(errors.New("one"))
	if b.State() != "half-open" {
		t.Fatalf("state %q", b.State())
	}
	b.Record(nil)
	if b.State() != "closed" {
		t.Fatalf("success did not reset state: %q", b.State())
	}
	b.Record(errors.New("two"))
	if err := b.Allow(); err != nil {
		t.Fatalf("breaker should not be open after a reset: %v", err)
	}
}

func TestBreakerThresholdOneOpensImmediately(t *testing.T) {
	b := NewBreaker(1, time.Hour)
	b.Record(errors.New("fail"))
	if b.State() != "open" {
		t.Fatalf("state %q", b.State())
	}
	if err := b.Allow(); err == nil {
		t.Fatal("threshold-1 breaker stayed closed")
	}
}

func TestBreakerResetsAfterResetWindow(t *testing.T) {
	b := NewBreaker(1, 20*time.Millisecond)
	b.Record(errors.New("fail"))
	if err := b.Allow(); err == nil {
		t.Fatal("breaker should be open")
	}
	if state := b.State(); state != "open" {
		t.Fatalf("state before reset: %q", state)
	}
	time.Sleep(35 * time.Millisecond)
	// State() reports half-open until Allow() performs the reset.
	if state := b.State(); state != "half-open" {
		t.Fatalf("state after reset window before Allow: %q", state)
	}
	if err := b.Allow(); err != nil {
		t.Fatalf("breaker did not reset: %v", err)
	}
	if state := b.State(); state != "closed" {
		t.Fatalf("state after Allow: %q", state)
	}
}

func TestBreakerConcurrentRecordAndAllow(t *testing.T) {
	b := NewBreaker(50, time.Hour)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				b.Record(errors.New("fail"))
			} else {
				b.Record(nil)
			}
		}(i)
		go func() {
			defer wg.Done()
			_ = b.Allow()
			_ = b.State()
		}()
	}
	wg.Wait()
	if state := b.State(); state != "closed" && state != "half-open" && state != "open" {
		t.Fatalf("unexpected state %q", state)
	}
}

// ---------------------------------------------------------------------------
// Idempotency
// ---------------------------------------------------------------------------

func TestIdempotencyOnceFirstCallerWins(t *testing.T) {
	i := NewIdempotency()
	if !i.Once("write-1") {
		t.Fatal("first call must win")
	}
	for n := 0; n < 5; n++ {
		if i.Once("write-1") {
			t.Fatalf("duplicate call %d succeeded", n)
		}
	}
	if got := i.Count(); got != 1 {
		t.Fatalf("count %d, want 1", got)
	}
}

func TestIdempotencyDistinctKeysIndependent(t *testing.T) {
	i := NewIdempotency()
	keys := []string{"a", "b", "c", "", "a ", "A", "key\n"}
	for _, k := range keys {
		if !i.Once(k) {
			t.Fatalf("first use of %q failed", k)
		}
	}
	if got := i.Count(); got != len(keys) {
		t.Fatalf("count %d, want %d", got, len(keys))
	}
	for _, k := range keys {
		if i.Once(k) {
			t.Fatalf("reuse of %q succeeded", k)
		}
	}
}

func TestIdempotencyConcurrentExactlyOneWinner(t *testing.T) {
	const n = 200
	i := NewIdempotency()
	var wg sync.WaitGroup
	var winners atomic.Int64
	for j := 0; j < n; j++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i.Once("same-key") {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := winners.Load(); got != 1 {
		t.Fatalf("%d winners, want exactly 1", got)
	}
	if got := i.Count(); got != 1 {
		t.Fatalf("count %d", got)
	}
}

func TestIdempotencyConcurrentManyKeys(t *testing.T) {
	const keys = 100
	i := NewIdempotency()
	var wg sync.WaitGroup
	for k := 0; k < keys; k++ {
		for dup := 0; dup < 4; dup++ {
			wg.Add(1)
			go func(k int) {
				defer wg.Done()
				_ = i.Once(fmt.Sprintf("key-%d", k))
			}(k)
		}
	}
	wg.Wait()
	if got := i.Count(); got != keys {
		t.Fatalf("count %d, want %d", got, keys)
	}
}

// ---------------------------------------------------------------------------
// Timeout
// ---------------------------------------------------------------------------

func TestTimeoutPropagatesResultAndError(t *testing.T) {
	if err := Timeout(context.Background(), time.Second, func(ctx context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("nil result: %v", err)
	}
	sentinel := errors.New("fn failure")
	if err := Timeout(context.Background(), time.Second, func(context.Context) error {
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("error not propagated: %v", err)
	}
}

func TestTimeoutGivesFnADeadline(t *testing.T) {
	var hasDeadline bool
	err := Timeout(context.Background(), 10*time.Millisecond, func(ctx context.Context) error {
		_, hasDeadline = ctx.Deadline()
		<-ctx.Done()
		return ctx.Err()
	})
	if !hasDeadline {
		t.Fatal("fn did not receive a deadline")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

func TestTimeoutParentCancellationWins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var called atomic.Bool
	err := Timeout(ctx, time.Hour, func(c context.Context) error {
		called.Store(true)
		return c.Err()
	})
	if !called.Load() || !errors.Is(err, context.Canceled) {
		t.Fatalf("called=%v err=%v", called.Load(), err)
	}
}

func TestTimeoutWithNegativeDurationExpiresImmediately(t *testing.T) {
	err := Timeout(context.Background(), -time.Second, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

func TestTimeoutDoesNotInterruptUncooperativeFn(t *testing.T) {
	// BUG (resilience.go:141-145): Timeout only *derives* a context; it never
	// waits for fn to return. A function that ignores ctx keeps running past
	// the deadline, so the helper does not provide the hard timeout its
	// package comment promises. This test documents the current behaviour.
	release := make(chan struct{})
	go func() {
		time.Sleep(25 * time.Millisecond)
		close(release)
	}()
	start := time.Now()
	err := Timeout(context.Background(), time.Millisecond, func(context.Context) error {
		<-release
		return nil
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed < 20*time.Millisecond {
		t.Fatalf("expected fn to run past the 1ms deadline, returned after %v", elapsed)
	}
}
