package killswitch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newTestSwitch creates a switch without the watchdog goroutine.
func newTestSwitch(t *testing.T) (*Switch, context.Context) {
	t.Helper()
	s, ctx := New(context.Background(), 0)
	return s, ctx
}

// ---------------------------------------------------------------------------
// New / initial state
// ---------------------------------------------------------------------------

func TestNewStartsUnhaltedWithLiveContext(t *testing.T) {
	s, ctx := newTestSwitch(t)
	if ctx.Err() != nil {
		t.Fatalf("fresh context cancelled: %v", ctx.Err())
	}
	halted, reason := s.Halted()
	if halted || reason != "" {
		t.Fatalf("fresh switch halted=%v reason=%q", halted, reason)
	}
	if evs := s.Events(); len(evs) != 0 {
		t.Fatalf("fresh switch has events: %+v", evs)
	}
	if err := s.Guard(ctx); err != nil {
		t.Fatalf("fresh guard failed: %v", err)
	}
	if age := s.HeartbeatAge(); age < 0 || age > time.Second {
		t.Fatalf("unexpected heartbeat age %v", age)
	}
	if err := s.Guard(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestBeatRefreshesHeartbeatAge(t *testing.T) {
	s, _ := newTestSwitch(t)
	s.heartbeat.Store(time.Now().Add(-time.Hour).UnixNano())
	if age := s.HeartbeatAge(); age < 30*time.Minute {
		t.Fatalf("age should reflect the stored timestamp, got %v", age)
	}
	s.Beat()
	if age := s.HeartbeatAge(); age > time.Second {
		t.Fatalf("Beat did not refresh the heartbeat: %v", age)
	}
}

// ---------------------------------------------------------------------------
// Halt / reason / events
// ---------------------------------------------------------------------------

func TestHaltRecordsReasonSourceAndCancelsContext(t *testing.T) {
	s, ctx := newTestSwitch(t)
	before := time.Now()
	s.Halt("suspicious checkout", "monitor")
	after := time.Now()

	halted, reason := s.Halted()
	if !halted || reason != "suspicious checkout" {
		t.Fatalf("halted=%v reason=%q", halted, reason)
	}
	if ctx.Err() != context.Canceled {
		t.Fatalf("in-flight context not cancelled: %v", ctx.Err())
	}
	evs := s.Events()
	if len(evs) != 1 {
		t.Fatalf("expected one event, got %+v", evs)
	}
	ev := evs[0]
	if ev.Reason != "suspicious checkout" || ev.Source != "monitor" {
		t.Fatalf("event mismatch: %+v", ev)
	}
	if ev.At.Before(before) || ev.At.After(after) {
		t.Fatalf("event timestamp %v outside [%v,%v]", ev.At, before, after)
	}
}

func TestHaltIsIdempotentAndFirstReasonWins(t *testing.T) {
	s, _ := newTestSwitch(t)
	s.Halt("first reason", "monitor")
	s.Halt("second reason", "watchdog")
	s.Halt("third reason", "web-button")
	halted, reason := s.Halted()
	if !halted || reason != "first reason" {
		t.Fatalf("halted=%v reason=%q", halted, reason)
	}
	if evs := s.Events(); len(evs) != 1 || evs[0].Source != "monitor" {
		t.Fatalf("duplicate halt events: %+v", evs)
	}
}

func TestEventsReturnsDefensiveCopy(t *testing.T) {
	s, _ := newTestSwitch(t)
	s.Halt("original", "test")
	evs := s.Events()
	evs[0].Reason = "tampered"
	evs = append(evs, HaltEvent{Reason: "injected"})
	fresh := s.Events()
	if len(fresh) != 1 || fresh[0].Reason != "original" {
		t.Fatalf("Events() leaked internal slice: %+v", fresh)
	}
}

func TestConcurrentHaltsProduceExactlyOneEvent(t *testing.T) {
	const n = 128
	s, ctx := newTestSwitch(t)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s.Halt("reason-"+string(rune('a'+i%26)), "source-"+string(rune('a'+i%26)))
		}(i)
	}
	wg.Wait()
	if ctx.Err() != context.Canceled {
		t.Fatal("halt did not cancel context")
	}
	if evs := s.Events(); len(evs) != 1 {
		t.Fatalf("%d events from concurrent halts: %+v", len(evs), evs)
	}
}

func TestHaltWithEmptyReasonAndSource(t *testing.T) {
	s, _ := newTestSwitch(t)
	s.Halt("", "")
	halted, reason := s.Halted()
	if !halted || reason != "" {
		t.Fatalf("halted=%v reason=%q", halted, reason)
	}
	evs := s.Events()
	if len(evs) != 1 || evs[0].Source != "" || evs[0].At.IsZero() {
		t.Fatalf("unexpected event: %+v", evs)
	}
	if err := s.Guard(context.Background()); err == nil || !strings.Contains(err.Error(), "kill switch engaged") {
		t.Fatalf("guard after empty-reason halt: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Guard
// ---------------------------------------------------------------------------

func TestGuardRejectsAfterHalt(t *testing.T) {
	s, ctx := newTestSwitch(t)
	s.Halt("operator stop", "web-button")
	err := s.Guard(ctx)
	if err == nil {
		t.Fatal("guard allowed an action after halt")
	}
	if !strings.Contains(err.Error(), "kill switch engaged: operator stop") {
		t.Fatalf("guard error should carry the reason: %v", err)
	}
}

func TestGuardChecksHaltBeforeContext(t *testing.T) {
	s, ctx := newTestSwitch(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	s.Halt("halt wins", "test")
	err := s.Guard(canceled)
	if err == nil || !strings.Contains(err.Error(), "kill switch engaged") {
		t.Fatalf("halt must take precedence: %v", err)
	}
	_ = ctx
}

func TestGuardPropagatesContextErrorsBeforeHalt(t *testing.T) {
	s, _ := newTestSwitch(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Guard(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	deadlineCtx, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	if err := s.Guard(deadlineCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

func TestGuardAfterParentDeadlineWithNoHalt(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	s, _ := New(parent, 0)
	time.Sleep(35 * time.Millisecond)
	if err := s.Guard(parent); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
	if halted, _ := s.Halted(); halted {
		t.Fatal("deadline alone must not engage the kill switch")
	}
}

func TestConcurrentHaltAndGuard(t *testing.T) {
	const goroutines = 200
	s, ctx := newTestSwitch(t)
	var wg sync.WaitGroup
	start := make(chan struct{})
	var guardErrors atomic.Int64

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := s.Guard(ctx); err != nil {
				guardErrors.Add(1)
			}
		}()
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			s.Halt("concurrent", "test")
		}(i)
	}
	close(start)
	wg.Wait()

	if halted, _ := s.Halted(); !halted {
		t.Fatal("switch not halted after concurrent calls")
	}
	if err := s.Guard(ctx); err == nil {
		t.Fatal("post-halt guard must reject")
	}
	if got := guardErrors.Load(); got == 0 {
		t.Fatal("no guard observed the halt")
	}
}

// ---------------------------------------------------------------------------
// Subscribe
// ---------------------------------------------------------------------------

func TestSubscriberReceivesHaltEvent(t *testing.T) {
	s, _ := newTestSwitch(t)
	ch, unsubscribe := s.Subscribe()
	defer unsubscribe()
	s.Halt("reported", "monitor")
	select {
	case ev := <-ch:
		if ev.Reason != "reported" || ev.Source != "monitor" || ev.At.IsZero() {
			t.Fatalf("bad event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive the halt event")
	}
}

func TestMultipleSubscribersAllReceiveEvent(t *testing.T) {
	s, _ := newTestSwitch(t)
	ch1, un1 := s.Subscribe()
	defer un1()
	ch2, un2 := s.Subscribe()
	defer un2()
	s.Halt("broadcast", "test")
	for name, ch := range map[string]<-chan HaltEvent{"one": ch1, "two": ch2} {
		select {
		case ev := <-ch:
			if ev.Reason != "broadcast" {
				t.Fatalf("%s got %+v", name, ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s did not receive event", name)
		}
	}
}

func TestUnsubscribedListenerDoesNotReceiveEvent(t *testing.T) {
	s, _ := newTestSwitch(t)
	ch, unsubscribe := s.Subscribe()
	unsubscribe()
	s.Halt("ignored", "test")
	select {
	case ev := <-ch:
		t.Fatalf("unsubscribed channel received %+v", ev)
	default:
	}
}

func TestSubscribeAfterHaltReceivesNothing(t *testing.T) {
	// Documenting current behaviour: listeners are snapshotted inside Halt,
	// so subscribing after a halt never delivers the already-emitted event.
	s, _ := newTestSwitch(t)
	s.Halt("early", "test")
	ch, unsubscribe := s.Subscribe()
	defer unsubscribe()
	select {
	case ev := <-ch:
		t.Fatalf("late subscriber received %+v", ev)
	default:
	}
}

func TestHaltDoesNotBlockOnFullListenerChannel(t *testing.T) {
	s, _ := newTestSwitch(t)
	_, unsubscribe := s.Subscribe()
	defer unsubscribe()
	// Subscribe exposes a receive-only channel, but Halt uses the internal
	// bidirectional one; fill that buffer directly.
	var ch chan HaltEvent
	for _, c := range s.listeners {
		ch = c
		break
	}
	if ch == nil {
		t.Fatal("listener was not registered")
	}
	for i := 0; i < cap(ch); i++ {
		ch <- HaltEvent{Reason: "filler"}
	}
	done := make(chan struct{})
	go func() {
		s.Halt("non-blocking", "test")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Halt blocked on a full listener channel")
	}
	if len(s.Events()) != 1 {
		t.Fatal("event was not recorded")
	}
}

// ---------------------------------------------------------------------------
// Watchdog / heartbeat deadlines
// ---------------------------------------------------------------------------

func TestWatchdogHaltsWhenHeartbeatIsLost(t *testing.T) {
	s, ctx := New(context.Background(), 300*time.Millisecond)
	defer s.Halt("cleanup", "test") // stops the watchdog goroutine
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog did not halt after the dead-man deadline")
	}
	halted, reason := s.Halted()
	if !halted {
		t.Fatal("switch not halted by watchdog")
	}
	if reason != "dead-man switch: heartbeat lost" {
		t.Fatalf("wrong watchdog reason %q", reason)
	}
	evs := s.Events()
	if len(evs) != 1 || evs[0].Source != "watchdog" {
		t.Fatalf("watchdog event mismatch: %+v", evs)
	}
	if err := s.Guard(ctx); err == nil {
		t.Fatal("guard should reject after watchdog halt")
	}
}

func TestHeartbeatKeepsWatchdogAtBay(t *testing.T) {
	s, ctx := New(context.Background(), 300*time.Millisecond)
	defer s.Halt("cleanup", "test")
	stopBeating := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopBeating:
				return
			case <-ticker.C:
				s.Beat()
			}
		}
	}()
	time.Sleep(900 * time.Millisecond) // three dead-man windows
	if halted, _ := s.Halted(); halted {
		t.Fatal("heartbeat was ignored by the watchdog")
	}
	if ctx.Err() != nil {
		t.Fatalf("context cancelled despite heartbeats: %v", ctx.Err())
	}
	close(stopBeating)
	wg.Wait()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog did not halt after heartbeats stopped")
	}
}

func TestManualHaltStopsWatchdogBeforeDeadline(t *testing.T) {
	s, ctx := New(context.Background(), time.Hour)
	s.Halt("manual", "test")
	if ctx.Err() != context.Canceled {
		t.Fatal("manual halt did not cancel")
	}
	// A second halt must not panic by closing s.stop twice.
	s.Halt("again", "test")
	if evs := s.Events(); len(evs) != 1 {
		t.Fatalf("duplicate events: %+v", evs)
	}
}

// ---------------------------------------------------------------------------
// Finding
// ---------------------------------------------------------------------------

func TestNewHaltFinding(t *testing.T) {
	ev := HaltEvent{At: time.Unix(12345, 0).UTC(), Reason: "bad tool", Source: "monitor"}
	f := NewHaltFinding(ev)
	if !strings.HasPrefix(f.ID, "f_") || len(f.ID) < 4 {
		t.Fatalf("finding ID %q", f.ID)
	}
	if f.Kind != "kill-switch" || f.Severity != "critical" {
		t.Fatalf("finding kind/severity %q/%q", f.Kind, f.Severity)
	}
	if f.Source != "monitor" || f.Detail != "bad tool" || !f.At.Equal(ev.At) {
		t.Fatalf("finding content mismatch: %+v", f)
	}
	if !strings.Contains(f.String(), "CRITICAL") || !strings.Contains(f.String(), "bad tool") {
		t.Fatalf("finding string %q", f.String())
	}
}

func TestNewHaltFindingIDsAreUnique(t *testing.T) {
	ev := HaltEvent{Reason: "x"}
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		id := NewHaltFinding(ev).ID
		if seen[id] {
			t.Fatalf("duplicate finding id %q", id)
		}
		seen[id] = true
	}
}

func TestHaltEventJSONShape(t *testing.T) {
	ev := HaltEvent{At: time.Unix(0, 0).UTC(), Reason: "r", Source: "s"}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, key := range []string{`"at":`, `"reason":"r"`, `"source":"s"`} {
		if !strings.Contains(text, key) {
			t.Fatalf("JSON missing %s: %s", key, text)
		}
	}
	var roundTrip HaltEvent
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.Reason != "r" || roundTrip.Source != "s" || !roundTrip.At.Equal(ev.At) {
		t.Fatalf("round-trip mismatch: %+v", roundTrip)
	}
	f := NewHaltFinding(ev)
	if f.Detail != ev.Reason || f.Source != ev.Source {
		t.Fatalf("lossy conversion: %+v", f)
	}
}
