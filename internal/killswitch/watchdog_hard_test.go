package killswitch

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

// waitFor polls cond until it is true or the timeout expires.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

// waitGoroutinesAtMost waits for the goroutine count to settle back to max.
func waitGoroutinesAtMost(t *testing.T, max int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= max {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine count %d exceeds %d after %v", runtime.NumGoroutine(), max, timeout)
}

func isHalted(s *Switch) bool {
	halted, _ := s.Halted()
	return halted
}

// ---------------------------------------------------------------------------
// Regression: parent cancellation must stop the watchdog (no goroutine leak)
// ---------------------------------------------------------------------------

func TestWatchdogTerminatesOnParentCancel(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()

	parent, cancel := context.WithCancel(context.Background())
	s, ctx := New(parent, time.Hour) // dead-man is far away; only cancel can stop it
	defer s.Halt("cleanup", "test")
	ch, unsubscribe := s.Subscribe()
	defer unsubscribe()

	cancel()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("child context did not observe parent cancellation")
	}
	// The watchdog must notice the cancellation and latch a halt well before
	// the one-hour dead-man deadline would ever fire.
	waitFor(t, 2*time.Second, func() bool { return isHalted(s) })

	halted, reason := s.Halted()
	if !halted || reason != runCancelledReason {
		t.Fatalf("halted=%v reason=%q (want %q)", halted, reason, runCancelledReason)
	}
	evs := s.Events()
	if len(evs) != 1 || evs[0].Reason != runCancelledReason || evs[0].Source != "watchdog" {
		t.Fatalf("unexpected events: %+v", evs)
	}

	// Existing subscribers are notified...
	select {
	case ev := <-ch:
		if ev.Reason != runCancelledReason {
			t.Fatalf("subscriber got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive the cancellation halt")
	}

	// ...and subscribers arriving after the halt still learn about it.
	late, unlate := s.Subscribe()
	defer unlate()
	select {
	case ev := <-late:
		if ev.Reason != runCancelledReason {
			t.Fatalf("late subscriber got %+v", ev)
		}
	default:
		t.Fatal("late subscriber did not receive the latched halt")
	}

	// Halt stays idempotent: a later manual halt keeps the first reason.
	s.Halt("manual after cancel", "test")
	if _, again := s.Halted(); again != runCancelledReason {
		t.Fatalf("later Halt overwrote the reason: %q", again)
	}
	if got := len(s.Events()); got != 1 {
		t.Fatalf("%d events after idempotent Halt: %+v", got, s.Events())
	}

	// The watchdog goroutine (and the context propagation goroutine) must be
	// gone, not parked until the dead-man deadline.
	waitGoroutinesAtMost(t, baseline+2, 3*time.Second)
}

func TestWatchdogTerminatesOnParentDeadline(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	s, ctx := New(parent, time.Hour)
	defer s.Halt("cleanup", "test")

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("child context did not observe the deadline")
	}
	waitFor(t, 2*time.Second, func() bool { return isHalted(s) })
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("ctx.Err() = %v, want DeadlineExceeded", ctx.Err())
	}
	if halted, reason := s.Halted(); !halted || reason != runCancelledReason {
		t.Fatalf("deadline did not latch the cancellation halt (halted=%v reason=%q)", halted, reason)
	}
}

func TestFortyRunsWithParentCancelDoNotLeakGoroutines(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()
	const runs = 40

	for i := 0; i < runs; i++ {
		parent, cancel := context.WithCancel(context.Background())
		s, _ := New(parent, time.Hour)
		cancel()
		// Each watchdog must latch its halt promptly; without the ctx.Done()
		// case it would stay alive for the entire (one-hour) dead-man window.
		waitFor(t, 2*time.Second, func() bool { return isHalted(s) })
		s.Halt("cleanup", "test") // no-op; reinforces idempotency
	}

	// Allow the scheduler to reap the exited goroutines. Linear growth here
	// (40 live watchdogs) is exactly the DoS this regression guards against.
	waitGoroutinesAtMost(t, baseline+2, 3*time.Second)
}

// ---------------------------------------------------------------------------
// Explicit Halt still behaves normally while a watchdog is active
// ---------------------------------------------------------------------------

func TestHaltStillWorksWithWatchdogActive(t *testing.T) {
	runtime.GC()
	baseline := runtime.NumGoroutine()

	s, ctx := New(context.Background(), time.Hour)
	ch, unsubscribe := s.Subscribe()
	defer unsubscribe()

	before := time.Now()
	s.Halt("manual stop", "monitor")
	after := time.Now()

	halted, reason := s.Halted()
	if !halted || reason != "manual stop" {
		t.Fatalf("halted=%v reason=%q", halted, reason)
	}
	if ctx.Err() != context.Canceled {
		t.Fatalf("in-flight context not cancelled: %v", ctx.Err())
	}
	evs := s.Events()
	if len(evs) != 1 || evs[0].Reason != "manual stop" || evs[0].Source != "monitor" {
		t.Fatalf("event mismatch: %+v", evs)
	}
	if evs[0].At.Before(before) || evs[0].At.After(after) {
		t.Fatalf("event timestamp %v outside [%v,%v]", evs[0].At, before, after)
	}
	select {
	case ev := <-ch:
		if !strings.Contains(ev.Reason, "manual stop") {
			t.Fatalf("subscriber got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive the halt event")
	}

	// Idempotency and the late-subscriber latch are unchanged.
	s.Halt("second reason", "watchdog")
	if _, again := s.Halted(); again != "manual stop" {
		t.Fatalf("later Halt overwrote the reason: %q", again)
	}
	late, unlate := s.Subscribe()
	defer unlate()
	select {
	case ev := <-late:
		if ev.Reason != "manual stop" {
			t.Fatalf("late subscriber got %+v", ev)
		}
	default:
		t.Fatal("late subscriber did not receive the latched halt")
	}

	// Halt closed s.stop, so the watchdog must have exited too.
	waitGoroutinesAtMost(t, baseline+2, 3*time.Second)
}

func TestParentCancelAfterHaltKeepsFirstReason(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	s, _ := New(parent, time.Hour)

	s.Halt("operator stop", "web-button")
	cancel()

	// Give the watchdog a chance to observe the now-closed context.
	time.Sleep(50 * time.Millisecond)
	halted, reason := s.Halted()
	if !halted || reason != "operator stop" {
		t.Fatalf("halted=%v reason=%q (want first reason)", halted, reason)
	}
	if evs := s.Events(); len(evs) != 1 || evs[0].Source != "web-button" {
		t.Fatalf("duplicate/mutated events: %+v", evs)
	}
	if err := s.Guard(parent); err == nil || !strings.Contains(err.Error(), "operator stop") {
		t.Fatalf("guard must report the original reason: %v", err)
	}
}
