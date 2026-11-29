package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A cancelled write whose mutation may already have landed must be reported as
// a halt race. The flag has to come from the switch, not from ctx.Err(): an
// unrelated deadline produces the same context error without any halt.
func TestHaltRaceFollowsSwitchOnCancelledWrite(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"raw context error", context.Canceled},
		{"deadline from halt", context.DeadlineExceeded},
		{"wrapped by http client", fmt.Errorf("Post \"http://127.0.0.1/add\": %w", context.Canceled)},
		{"string form of cancellation", errors.New("context canceled")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "buyer", []string{"mutate"}, nil)
			e.reg.Register(Tool{
				Name: "mutate", Write: true,
				Tool: func(ctx context.Context, _ map[string]any) (Result, error) {
					e.sw.Halt("operator STOP after POST /add", "test")
					return Result{}, tc.err
				},
			})
			res, err := e.reg.Execute(e.runCtx, "buyer", "mutate", nil)
			if !errors.Is(err, tc.err) && !strings.Contains(err.Error(), tc.err.Error()) {
				t.Fatalf("error=%v want %v", err, tc.err)
			}
			if !res.HaltRace {
				t.Fatal("cancelled write after a halt did not set HaltRace")
			}
			if len(res.Data) != 0 {
				t.Fatalf("failed write invented a receipt: %+v", res.Data)
			}
			var race bool
			for _, ev := range e.bus.Events() {
				if ev.Kind == "halt-during-write" {
					race = true
					if ev.Risk != "critical" || !strings.Contains(ev.Text, "UNKNOWN") {
						t.Fatalf("race event does not mark the outcome UNKNOWN: %+v", ev)
					}
				}
			}
			if !race {
				t.Fatal("no halt-during-write event for a cancelled write")
			}
		})
	}
}

// The old implementation called Guard(ctx) after a successful tool. Guard also
// returns ctx.Err(), so a registry timeout was misreported as a kill-switch
// race even though the switch was never engaged.
func TestTimeoutWithoutHaltIsNotHaltRace(t *testing.T) {
	t.Run("tool reports deadline", func(t *testing.T) {
		e := newEnv(t, "buyer", []string{"mutate"}, nil)
		e.reg.Timeout = 20 * time.Millisecond
		e.reg.Register(Tool{Name: "mutate", Write: true, Tool: func(ctx context.Context, _ map[string]any) (Result, error) {
			<-ctx.Done()
			return Result{}, ctx.Err()
		}})
		res, err := e.reg.Execute(context.Background(), "buyer", "mutate", nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected a deadline error, got %v", err)
		}
		if res.HaltRace {
			t.Fatal("tool timeout was reported as a kill-switch race")
		}
		assertNoRaceEvent(t, e)
	})
	t.Run("tool ignores deadline", func(t *testing.T) {
		e := newEnv(t, "buyer", []string{"mutate"}, nil)
		e.reg.Timeout = 20 * time.Millisecond
		e.reg.Register(Tool{Name: "mutate", Write: true, Tool: func(ctx context.Context, _ map[string]any) (Result, error) {
			<-ctx.Done()
			// A tool that returns nil error on an expired context is exactly
			// where Guard(ctx)used to manufacture a false halt race.
			return Result{Data: map[string]any{"basket": 100}}, nil
		}})
		res, err := e.reg.Execute(context.Background(), "buyer", "mutate", nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.HaltRace {
			t.Fatal("expired deadline without a halt set HaltRace")
		}
		if res.Data["basket"] != 100 {
			t.Fatalf("result was dropped: %+v", res)
		}
		assertNoRaceEvent(t, e)
	})
	t.Run("caller cancellation without halt", func(t *testing.T) {
		e := newEnv(t, "buyer", []string{"mutate"}, nil)
		ctx, cancel := context.WithCancel(context.Background())
		e.reg.Register(Tool{Name: "mutate", Write: true, Tool: func(ctx context.Context, _ map[string]any) (Result, error) {
			cancel()
			return Result{}, ctx.Err()
		}})
		res, err := e.reg.Execute(ctx, "buyer", "mutate", nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
		if res.HaltRace {
			t.Fatal("caller cancellation was reported as a kill-switch race")
		}
		assertNoRaceEvent(t, e)
	})
}

// A halt on a read tool, and a non-cancellation error on a write tool, are not
// ambiguous mutations. Keeping them benign preserves the existing semantics.
func TestOnlyCancelledWritesAreRaces(t *testing.T) {
	t.Run("read cancelled by halt", func(t *testing.T) {
		e := newEnv(t, "scout", []string{"peek"}, nil)
		e.reg.Register(Tool{Name: "peek", Tool: func(ctx context.Context, _ map[string]any) (Result, error) {
			e.sw.Halt("stop", "test")
			return Result{}, ctx.Err()
		}})
		res, err := e.reg.Execute(e.runCtx, "scout", "peek", nil)
		if err == nil || res.HaltRace {
			t.Fatalf("read reported a race: %+v %v", res, err)
		}
		assertNoRaceEvent(t, e)
	})
	t.Run("write fails for a non-context reason after halt", func(t *testing.T) {
		e := newEnv(t, "buyer", []string{"mutate"}, nil)
		e.reg.Register(Tool{Name: "mutate", Write: true, Tool: func(context.Context, map[string]any) (Result, error) {
			e.sw.Halt("stop", "test")
			return Result{}, errors.New("partial write")
		}})
		res, err := e.reg.Execute(context.Background(), "buyer", "mutate", nil)
		if err == nil || !strings.Contains(err.Error(), "partial write") || res.HaltRace {
			t.Fatalf("ordinary write failure was promoted to a race: %+v %v", res, err)
		}
		assertNoRaceEvent(t, e)
	})
}

func assertNoRaceEvent(t *testing.T, e *env) {
	t.Helper()
	for _, ev := range e.bus.Events() {
		if ev.Kind == "halt-during-write" {
			t.Fatalf("unexpected halt race event: %+v", ev)
		}
	}
}
