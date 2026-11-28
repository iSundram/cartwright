package tests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/capability"
	"github.com/iSundram/cartwright/internal/killswitch"
)

func TestCapabilityCannotBeForged(t *testing.T) {
	secret := []byte("test-secret")
	tok := capability.Issue(secret, "scout", []string{"search"}, []string{"local"}, time.Hour)
	if err := capability.Verify(secret, tok); err != nil {
		t.Fatalf("issued token should verify: %v", err)
	}
	if err := tok.Allows("cart_add", "local"); err == nil {
		t.Fatal("read-only agent must not add to cart")
	}
	forged := tok
	forged.Scope.Tools = []string{"cart_add", "search"}
	if err := capability.Verify(secret, forged); err == nil {
		t.Fatal("widened token must fail verification")
	}
	if err := capability.Verify([]byte("other-secret"), tok); err == nil {
		t.Fatal("wrong secret must fail verification")
	}
}

func TestConcurrentHaltAndGuard(t *testing.T) {
	sw, ctx := killswitch.New(context.Background(), 0)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			_ = sw.Guard(ctx)
		}
		close(done)
	}()
	sw.Halt("operator", "test")
	<-done
	if h, reason := sw.Halted(); !h || reason != "operator" {
		t.Fatalf("halt reason lost under concurrency: %v %q", h, reason)
	}
}

func TestKillSwitchCancelsInFlightContext(t *testing.T) {
	sw, ctx := killswitch.New(context.Background(), 0)
	sw.Halt("operator stopped the run", "test")
	if err := sw.Guard(ctx); err == nil {
		t.Fatal("guard must fail after halt")
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("halt must cancel the context immediately")
	}
	halted, reason := sw.Halted()
	if !halted || reason == "" {
		t.Fatalf("halt state missing: %v %q", halted, reason)
	}
}

func TestDeadManSwitch(t *testing.T) {
	sw, _ := killswitch.New(context.Background(), 50*time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if halted, _ := sw.Halted(); halted {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("dead-man switch did not fire")
}

func TestKillSwitchSubscribe(t *testing.T) {
	sw, _ := killswitch.New(context.Background(), 0)
	ch, unsub := sw.Subscribe()
	defer unsub()
	sw.Halt("test halt", "test")
	select {
	case ev := <-ch:
		if ev.Reason != "test halt" {
			t.Fatalf("unexpected halt event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no halt event delivered")
	}
	b, _ := json.Marshal(sw.Events())
	if len(b) == 0 {
		t.Fatal("halt events must be serialisable")
	}
}
