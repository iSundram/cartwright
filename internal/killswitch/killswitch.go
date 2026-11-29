// Package killswitch implements immediate, mid-action cancellation.
// A halt cancels the context passed into the browser world, so an in-flight
// action is aborted rather than allowed to finish.
package killswitch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iSundram/cartwright/internal/model"
)

type HaltEvent struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
	Source string    `json:"source"`
}

type Switch struct {
	mu        sync.Mutex
	cancel    context.CancelFunc
	halted    atomic.Bool
	reason    string
	events    []HaltEvent
	listeners map[int]chan HaltEvent
	nextID    int
	heartbeat atomic.Int64
	deadman   time.Duration
	stop      chan struct{}
}

// New wires a cancellable context into the run. Call ctx() everywhere.
func New(parent context.Context, deadman time.Duration) (*Switch, context.Context) {
	ctx, cancel := context.WithCancel(parent)
	s := &Switch{
		cancel:    cancel,
		listeners: map[int]chan HaltEvent{},
		deadman:   deadman,
		stop:      make(chan struct{}),
	}
	s.heartbeat.Store(time.Now().UnixNano())
	if deadman > 0 {
		go s.watchDog(ctx)
	}
	return s, ctx
}

// runCancelledReason is latched when the owning run ends (deadline, signal or
// timeout) before an explicit Halt, so the watchdog can stop and late
// subscribers still learn that the run is over.
const runCancelledReason = "run context cancelled"

func (s *Switch) watchDog(ctx context.Context) {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ctx.Done():
			// The run ended without an explicit Halt. Latch a halt with a
			// reason (Halt is idempotent, so a real prior reason is kept) and
			// exit instead of lingering until the dead-man deadline fires.
			s.Halt(runCancelledReason, "watchdog")
			return
		case <-t.C:
			last := time.Unix(0, s.heartbeat.Load())
			if time.Since(last) > s.deadman && !s.halted.Load() {
				s.Halt("dead-man switch: heartbeat lost", "watchdog")
				return
			}
		}
	}
}

func (s *Switch) Beat() { s.heartbeat.Store(time.Now().UnixNano()) }

// HeartbeatAge is used by the dashboard to show how long ago the agent
// reported progress.
func (s *Switch) HeartbeatAge() time.Duration {
	return time.Since(time.Unix(0, s.heartbeat.Load()))
}

// Halt is idempotent and safe to call from any goroutine.
func (s *Switch) Halt(reason, source string) {
	s.mu.Lock()
	if !s.halted.CompareAndSwap(false, true) {
		s.mu.Unlock()
		return
	}
	ev := HaltEvent{At: time.Now(), Reason: reason, Source: source}
	s.reason = reason
	s.events = append(s.events, ev)
	listeners := make([]chan HaltEvent, 0, len(s.listeners))
	for _, ch := range s.listeners {
		listeners = append(listeners, ch)
	}
	s.mu.Unlock()

	s.cancel() // cancels in-flight tool calls

	for _, ch := range listeners {
		select {
		case ch <- ev:
		default:
		}
	}
	close(s.stop)
}

func (s *Switch) Halted() (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.halted.Load(), s.reason
}

func (s *Switch) Subscribe() (<-chan HaltEvent, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	ch := make(chan HaltEvent, 8)
	s.listeners[id] = ch
	// A subscriber that arrives after the STOP must still learn about it.
	if s.halted.Load() && len(s.events) > 0 {
		select {
		case ch <- s.events[len(s.events)-1]:
		default:
		}
	}
	return ch, func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

func (s *Switch) Events() []HaltEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]HaltEvent(nil), s.events...)
}

// Context returns an error-carrying context for tools to check.
func (s *Switch) Guard(ctx context.Context) error {
	if s.halted.Load() {
		_, reason := s.Halted() // locked read; Halt may be writing concurrently
		return fmt.Errorf("kill switch engaged: %s", reason)
	}
	return ctx.Err()
}

func NewHaltFinding(ev HaltEvent) model.Finding {
	return model.Finding{
		ID: model.NewID("f"), Kind: "kill-switch", Severity: "critical",
		Source: ev.Source, Detail: ev.Reason, At: ev.At,
	}
}

// ServeButton exposes a single-action halt over HTTP. Used by the demo and
// by the "press to stop everything" web control.
func (s *Switch) ServeButton(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/halt", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		reason := r.URL.Query().Get("reason")
		if reason == "" {
			reason = "halt requested via kill switch button"
		}
		s.Halt(reason, "web-button")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"halted": true, "reason": reason})
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		halted, reason := s.Halted()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"halted": halted, "reason": reason, "events": s.Events()})
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return srv.ListenAndServe()
}
