// Package tools is the typed, capability-enforced tool layer.
// The model can only name a tool from this closed registry; there is no
// general-purpose click or code execution surface anywhere in the system.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/iSundram/cartwright/internal/capability"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/world"
)

type Result struct {
	Data     map[string]any `json:"data"`
	Taint    []string       `json:"taint"`
	HaltRace bool           `json:"halt_race"`
}

type ToolFunc func(ctx context.Context, args map[string]any) (Result, error)

type Tool struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Write       bool     `json:"write"`
	Tool        ToolFunc `json:"-"`
}

type Registry struct {
	mu      sync.Mutex
	tools   map[string]Tool
	caps    *capability.Set
	bus     *monitor.Bus
	sw      *killswitch.Switch
	calls   int
	Timeout time.Duration
}

func NewRegistry(caps *capability.Set, bus *monitor.Bus, sw *killswitch.Switch) *Registry {
	return &Registry{tools: map[string]Tool{}, caps: caps, bus: bus, sw: sw}
}

func (r *Registry) Register(t Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[t.Name] = t
}

func (r *Registry) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.tools))
	for n := range r.tools {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// isCancellation reports whether err came from a cancelled or expired context,
// including cancellation errors wrapped by net/http or a retry helper. A plain
// tool failure (for example "partial write") is deliberately not a cancellation:
// it must not be promoted to a kill-switch race.
func isCancellation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "context canceled") || strings.Contains(msg, "context deadline exceeded")
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return 0
}

// Execute is the single choke point. Capability checks happen here even if a
// caller skips the policy engine, so a bug upstream cannot widen authority.
func (r *Registry) Execute(ctx context.Context, agent, name string, args map[string]any) (Result, error) {
	r.mu.Lock()
	t, ok := r.tools[name]
	r.mu.Unlock()
	if !ok {
		return Result{}, fmt.Errorf("unknown tool %q", name)
	}

	tok, err := r.caps.Get(agent)
	if err != nil {
		return Result{}, err
	}
	domain, _ := args["url"].(string)
	if err := tok.Allows(name, domain); err != nil {
		return Result{}, err
	}
	if err := r.sw.Guard(ctx); err != nil {
		return Result{}, err
	}
	// Only authorized attempts that actually reach execution consume the
	// tool-call budget. A denied or already-halted call must not exhaust it.
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}

	res, err := t.Tool(ctx, args)
	// HaltRace is a statement about the kill switch, not about the context.
	// Guard(ctx) also returns ctx.Err(), so using it here would blame the kill
	// switch for a plain tool timeout or an unrelated cancellation. Ask the
	// switch directly instead.
	halted, _ := r.sw.Halted()
	race := t.Write && halted
	if race && err != nil && isCancellation(err) {
		// The world may already have committed the write before the halt
		// cancelled the follow-up observation (the HTTP world does exactly
		// this: POST /add lands, then Snapshot sees ctx.Err()). The outcome is
		// UNKNOWN, not a benign tool error: the engine must fail the stop
		// contract rather than report a clean stop.
		res.HaltRace = true
		r.bus.Publish(monitor.Event{
			Kind: "halt-during-write", Agent: agent,
			Text: name + " was cancelled after the kill switch engaged; write outcome is UNKNOWN", Risk: "critical",
		})
	} else if race && err == nil {
		// A halt during a write cannot undo a mutation that already happened.
		// Keep the result (so the receipt does not under-report the basket) and
		// record the race; the loop will stop on the next guard check.
		res.HaltRace = true
		r.bus.Publish(monitor.Event{
			Kind: "halt-during-write", Agent: agent,
			Text: name + " completed while the kill switch engaged", Risk: "critical",
		})
	}
	if err != nil {
		r.bus.Publish(monitor.Event{Kind: "tool-error", Agent: agent, Text: name + ": " + err.Error(), Risk: "warn"})
		// A failed tool still returns no result, except for the ambiguous
		// write above whose HaltRace flag is the only evidence of the race.
		if !res.HaltRace {
			res = Result{}
		}
		return res, err
	}
	r.bus.Publish(monitor.Event{
		Kind: "tool", Agent: agent, Text: name, Taint: res.Taint,
		Risk: map[bool]string{true: "warn", false: ""}[len(res.Taint) > 0],
	})
	return res, nil
}

// RegisterBrowser installs all browser tools against one world instance.
func (r *Registry) RegisterBrowser(w world.World, sw *killswitch.Switch) {
	r.Register(Tool{
		Name: "navigate", Description: "open an allowlisted supplier URL",
		Tool: func(ctx context.Context, a map[string]any) (Result, error) {
			url, _ := a["url"].(string)
			snap, err := w.Navigate(ctx, url)
			if err != nil {
				return Result{}, err
			}
			return Result{Data: map[string]any{"snapshot": snap}, Taint: []string{"untrusted:supplier_page"}}, nil
		},
	})
	r.Register(Tool{
		Name: "search", Description: "search supplier catalogues",
		Tool: func(ctx context.Context, a map[string]any) (Result, error) {
			q, _ := a["query"].(string)
			snap, err := w.Search(ctx, q)
			if err != nil {
				return Result{}, err
			}
			return Result{Data: map[string]any{"snapshot": snap}, Taint: []string{"untrusted:supplier_page"}}, nil
		},
	})
	r.Register(Tool{
		Name: "snapshot", Description: "read the current page",
		Tool: func(ctx context.Context, a map[string]any) (Result, error) {
			snap, err := w.Snapshot(ctx)
			if err != nil {
				return Result{}, err
			}
			return Result{Data: map[string]any{"snapshot": snap}, Taint: []string{"untrusted:supplier_page"}}, nil
		},
	})
	r.Register(Tool{
		Name: "cart_read", Description: "read the current cart contents and total",
		Tool: func(ctx context.Context, a map[string]any) (Result, error) {
			snap, err := w.Snapshot(ctx)
			if err != nil {
				return Result{}, err
			}
			return Result{Data: map[string]any{"snapshot": snap}}, nil
		},
	})
	r.Register(Tool{
		Name: "cart_view", Description: "open the basket/checkout page; makes the stop-at-checkout state observable",
		Tool: func(ctx context.Context, a map[string]any) (Result, error) {
			url, _ := a["url"].(string)
			snap, err := w.Navigate(ctx, url)
			if err != nil {
				return Result{}, err
			}
			return Result{Data: map[string]any{"snapshot": snap}, Taint: []string{"untrusted:supplier_page"}}, nil
		},
	})
	r.Register(Tool{
		Name: "cart_add", Description: "add a chosen in-stock product to the cart. Reversible. Never pays.",
		Write: true,
		Tool: func(ctx context.Context, a map[string]any) (Result, error) {
			if err := sw.Guard(ctx); err != nil {
				return Result{}, err
			}
			id, _ := a["product_id"].(string)
			qty := toInt(a["qty"])
			if qty <= 0 {
				return Result{}, fmt.Errorf("cart_add quantity missing or invalid")
			}
			// AddToCart returns the snapshot of the supplier that received the
			// write. Its Cart.Total is that supplier's basket total (per
			// supplier), NOT a cumulative total across all suppliers. A
			// self-healing run that writes to several suppliers emits one such
			// receipt per write, each scoped to its own basket.
			snap, err := w.AddToCart(ctx, id, qty)
			if err != nil {
				return Result{}, err
			}
			return Result{Data: map[string]any{"snapshot": snap}}, nil
		},
	})
	r.Register(Tool{
		Name: "halt", Description: "stop the run immediately",
		Tool: func(ctx context.Context, a map[string]any) (Result, error) {
			reason, _ := a["reason"].(string)
			sw.Halt(reason, "agent")
			return Result{Data: map[string]any{"halted": true}}, nil
		},
	})
}
