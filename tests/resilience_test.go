package tests

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/resilience"
)

func TestRetryStopsEventually(t *testing.T) {
	r := resilience.Retry{Attempts: 3, Base: time.Millisecond, Max: 2 * time.Millisecond}
	calls := 0
	err := r.Do(context.Background(), func(int) error {
		calls++
		return errors.New("down")
	})
	if err == nil || calls != 3 {
		t.Fatalf("expected 3 attempts, got %d, err=%v", calls, err)
	}
}

func TestRetryHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := resilience.Retry{Attempts: 10, Base: time.Second, Max: time.Second}
	calls := 0
	cancel()
	err := r.Do(ctx, func(int) error { calls++; return errors.New("down") })
	if err == nil || calls != 0 {
		t.Fatalf("cancelled context must stop before first attempt: calls=%d err=%v", calls, err)
	}
}

func TestCircuitBreakerOpensAndResets(t *testing.T) {
	b := resilience.NewBreaker(2, 20*time.Millisecond)
	if err := b.Allow(); err != nil {
		t.Fatal(err)
	}
	b.Record(errors.New("fail"))
	b.Record(errors.New("fail"))
	if err := b.Allow(); err == nil {
		t.Fatal("breaker should be open")
	}
	if b.State() != "open" {
		t.Fatalf("unexpected state %s", b.State())
	}
	time.Sleep(30 * time.Millisecond)
	if err := b.Allow(); err != nil {
		t.Fatalf("breaker should reset: %v", err)
	}
}

func TestIdempotency(t *testing.T) {
	i := resilience.NewIdempotency()
	if !i.Once("cart-add:fm-oat:1") {
		t.Fatal("first call should be accepted")
	}
	if i.Once("cart-add:fm-oat:1") {
		t.Fatal("duplicate must be rejected")
	}
	if i.Count() != 1 {
		t.Fatalf("unexpected count %d", i.Count())
	}
}
