package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/capability"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/world"
)

type env struct {
	caps   *capability.Set
	bus    *monitor.Bus
	sw     *killswitch.Switch
	runCtx context.Context
	reg    *Registry
}

func newEnv(t *testing.T, agent string, toolNames, domains []string) *env {
	t.Helper()
	if len(domains) == 0 {
		domains = []string{"local"}
	}
	caps := capability.NewSet([]byte("registry-test-secret-not-from-untrusted-text"))
	caps.Issue(agent, append([]string(nil), toolNames...), append([]string(nil), domains...), time.Hour)
	sw, runCtx := killswitch.New(context.Background(), 0)
	bus := monitor.New()
	return &env{caps: caps, bus: bus, sw: sw, runCtx: runCtx, reg: NewRegistry(caps, bus, sw)}
}

func okTool(result Result) ToolFunc {
	return func(context.Context, map[string]any) (Result, error) { return result, nil }
}

func wantErrContains(t *testing.T, err error, fragment string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatalf("error %v does not contain %q", err, fragment)
	}
}

func TestRegisterNamesAndOverwrite(t *testing.T) {
	e := newEnv(t, "buyer", []string{"alpha", "probe"}, nil)
	if got := e.reg.Names(); len(got) != 0 {
		t.Fatalf("empty registry names: %v", got)
	}
	for _, name := range []string{"zeta", "alpha", "middle"} {
		e.reg.Register(Tool{Name: name, Tool: okTool(Result{Data: map[string]any{"version": "old"}})})
	}
	if got, want := e.reg.Names(), []string{"alpha", "middle", "zeta"}; !equalStrings(got, want) {
		t.Fatalf("Names()=%v want %v", got, want)
	}
	e.reg.Register(Tool{Name: "alpha", Tool: okTool(Result{Data: map[string]any{"version": "new"}})})
	if got := e.reg.Names(); len(got) != 3 {
		t.Fatalf("re-registering a name duplicated it: %v", got)
	}
	res, err := e.reg.Execute(context.Background(), "buyer", "alpha", nil)
	if err != nil || res.Data["version"] != "new" {
		t.Fatalf("overwritten tool not used: %+v %v", res, err)
	}
}

func equalStrings(a, b []string) bool {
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

func TestExecuteRejectsUnknownTool(t *testing.T) {
	for _, name := range []string{"", "click", "cart_add", "Pay"} {
		t.Run(fmt.Sprintf("name=%q", name), func(t *testing.T) {
			e := newEnv(t, "buyer", []string{"probe"}, nil)
			e.reg.Register(Tool{Name: "probe", Tool: okTool(Result{})})
			_, err := e.reg.Execute(context.Background(), "buyer", name, nil)
			wantErrContains(t, err, fmt.Sprintf("unknown tool %q", name))
			if e.reg.Calls() != 0 || len(e.bus.Events()) != 0 {
				t.Fatalf("denied call consumed budget or published an event: calls=%d events=%v",
					e.reg.Calls(), e.bus.Events())
			}
		})
	}
}

func TestCapabilityDenialsDoNotConsumeBudget(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(t *testing.T) (*env, string, string, map[string]any)
		wantErrMsg string
	}{
		{
			name: "agent without token",
			setup: func(t *testing.T) (*env, string, string, map[string]any) {
				e := newEnv(t, "buyer", []string{"cart_add"}, nil)
				e.reg.Register(Tool{Name: "cart_add", Tool: okTool(Result{})})
				return e, "scout", "cart_add", nil
			},
			wantErrMsg: "no capability issued to scout",
		},
		{
			name: "tool outside scope",
			setup: func(t *testing.T) (*env, string, string, map[string]any) {
				e := newEnv(t, "buyer", []string{"search"}, nil)
				e.reg.Register(Tool{Name: "cart_add", Tool: okTool(Result{})})
				return e, "buyer", "cart_add", nil
			},
			wantErrMsg: "no capability for tool cart_add",
		},
		{
			name: "forbidden domain",
			setup: func(t *testing.T) (*env, string, string, map[string]any) {
				e := newEnv(t, "buyer", []string{"navigate"}, []string{"supplier.example.com"})
				e.reg.Register(Tool{Name: "navigate", Tool: okTool(Result{})})
				return e, "buyer", "navigate", map[string]any{"url": "https://evil.example/"}
			},
			wantErrMsg: "may not reach",
		},
		{
			name: "expired capability",
			setup: func(t *testing.T) (*env, string, string, map[string]any) {
				e := newEnv(t, "buyer", []string{"search"}, nil)
				e.caps.Issue("buyer", []string{"search"}, nil, -time.Second)
				e.reg.Register(Tool{Name: "search", Tool: okTool(Result{})})
				return e, "buyer", "search", nil
			},
			wantErrMsg: "capability expired",
		},
		{
			name: "halted registry",
			setup: func(t *testing.T) (*env, string, string, map[string]any) {
				e := newEnv(t, "buyer", []string{"search"}, nil)
				e.reg.Register(Tool{Name: "search", Tool: okTool(Result{})})
				e.sw.Halt("operator", "test")
				return e, "buyer", "search", nil
			},
			wantErrMsg: "kill switch engaged: operator",
		},
		{
			name: "cancelled parent context",
			setup: func(t *testing.T) (*env, string, string, map[string]any) {
				e := newEnv(t, "buyer", []string{"search"}, nil)
				e.reg.Register(Tool{Name: "search", Tool: okTool(Result{})})
				return e, "buyer", "search", nil
			},
			wantErrMsg: "context canceled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, agent, name, args := tc.setup(t)
			ctx := context.Background()
			if tc.name == "cancelled parent context" {
				cancelCtx, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelCtx
			}
			_, err := e.reg.Execute(ctx, agent, name, args)
			wantErrContains(t, err, tc.wantErrMsg)
			if e.reg.Calls() != 0 {
				t.Fatalf("denied call consumed budget: %d", e.reg.Calls())
			}
			if len(e.bus.Events()) != 0 {
				t.Fatalf("denied call published events: %+v", e.bus.Events())
			}
		})
	}
}

func TestCapabilityDomainMatching(t *testing.T) {
	cases := []struct {
		name       string
		domains    []string
		url        string
		wantAllow  bool
	}{
		{"wildcard covers any host", []string{"*"}, "https://anything.example/", true},
		{"wildcard", []string{"*"}, "https://anything.example/", true},
		{"exact host", []string{"supplier.example.com"}, "https://supplier.example.com/item", true},
		{"dot suffix host", []string{".example.com"}, "https://sub.example.com/item", true},
		{"lookalike is rejected", []string{"supplier.example.com"}, "https://evil-supplier.example.com/", false},
		{"empty url skips check", []string{"supplier.example.com"}, "", true},
		{"port is ignored for host matching", []string{"127.0.0.1"}, "http://127.0.0.1:8081/", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "buyer", []string{"navigate"}, tc.domains)
			e.reg.Register(Tool{Name: "navigate", Tool: okTool(Result{Data: map[string]any{"ok": true}})})
			_, err := e.reg.Execute(context.Background(), "buyer", "navigate", map[string]any{"url": tc.url})
			if tc.wantAllow {
				if err != nil {
					t.Fatalf("expected authorized execution: %v", err)
				}
				if e.reg.Calls() != 1 {
					t.Fatalf("authorized call not counted: %d", e.reg.Calls())
				}
			} else {
				wantErrContains(t, err, "may not reach")
				if e.reg.Calls() != 0 {
					t.Fatalf("denied call consumed budget: %d", e.reg.Calls())
				}
			}
		})
	}
}

func TestHaltedRegistryStopsSubsequentCalls(t *testing.T) {
	e := newEnv(t, "buyer", []string{"cart_add"}, nil)
	var ran atomic.Int32
	e.reg.Register(Tool{Name: "cart_add", Tool: func(context.Context, map[string]any) (Result, error) {
		ran.Add(1)
		return Result{Data: map[string]any{"total": 100}}, nil
	}})
	if _, err := e.reg.Execute(context.Background(), "buyer", "cart_add", nil); err != nil {
		t.Fatalf("first call: %v", err)
	}
	e.sw.Halt("shutdown", "operator")
	if _, err := e.reg.Execute(context.Background(), "buyer", "cart_add", nil); err == nil {
		t.Fatal("call after halt was allowed")
	}
	if e.reg.Calls() != 1 || ran.Load() != 1 {
		t.Fatalf("halted call reached the tool: calls=%d ran=%d", e.reg.Calls(), ran.Load())
	}
	if len(e.bus.Events()) != 1 {
		t.Fatalf("halted call published an event: %+v", e.bus.Events())
	}
}

func TestCallsCountedOnlyForReachedTools(t *testing.T) {
	e := newEnv(t, "buyer", []string{"search"}, []string{"trusted.test"})
	var ran atomic.Int32
	e.reg.Register(Tool{Name: "search", Tool: func(context.Context, map[string]any) (Result, error) {
		n := ran.Add(1)
		if n == 2 {
			return Result{}, errors.New("supplier unavailable")
		}
		return Result{Data: map[string]any{"n": n}}, nil
	}})
	// Four denials: unknown tool, unissued agent capability, forbidden tool,
	// forbidden domain.
	_, _ = e.reg.Execute(context.Background(), "buyer", "click", nil)
	_, _ = e.reg.Execute(context.Background(), "scout", "search", nil)
	_, _ = e.reg.Execute(context.Background(), "buyer", "cart_add", nil)
	_, _ = e.reg.Execute(context.Background(), "buyer", "search", map[string]any{"url": "https://evil.test/"})
	if e.reg.Calls() != 0 || ran.Load() != 0 {
		t.Fatalf("denials consumed the budget: calls=%d ran=%d", e.reg.Calls(), ran.Load())
	}
	if _, err := e.reg.Execute(context.Background(), "buyer", "search", map[string]any{"url": "https://trusted.test/"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.reg.Execute(context.Background(), "buyer", "search", nil); err == nil {
		t.Fatal("expected the tool's own error")
	}
	if e.reg.Calls() != 2 || ran.Load() != 2 {
		t.Fatalf("reached calls not accounted: calls=%d ran=%d", e.reg.Calls(), ran.Load())
	}
	events := e.bus.Events()
	if len(events) != 2 || events[0].Kind != "tool" || events[1].Kind != "tool-error" || events[1].Risk != "warn" {
		t.Fatalf("unexpected monitor events: %+v", events)
	}
}

func TestTimeoutEnforcementAndErrorEvent(t *testing.T) {
	cases := []struct {
		name       string
		tool       ToolFunc
		wantErrMsg string
	}{
		{
			name: "tool waits for deadline",
			tool: func(ctx context.Context, _ map[string]any) (Result, error) {
				<-ctx.Done()
				return Result{}, ctx.Err()
			},
			wantErrMsg: "context deadline exceeded",
		},
		{
			name: "tool observes expiring context",
			tool: func(ctx context.Context, _ map[string]any) (Result, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 200*time.Millisecond {
					return Result{}, errors.New("tool did not receive the registry deadline")
				}
				return Result{Data: map[string]any{"ok": true}}, nil
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "buyer", []string{"slow"}, nil)
			e.reg.Timeout = 30 * time.Millisecond
			e.reg.Register(Tool{Name: "slow", Tool: tc.tool})
			start := time.Now()
			res, err := e.reg.Execute(context.Background(), "buyer", "slow", nil)
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Fatalf("timeout did not bound execution: %v", elapsed)
			}
			if tc.wantErrMsg != "" {
				wantErrContains(t, err, tc.wantErrMsg)
				if !reflectResultZero(res) {
					t.Fatalf("error path returned a result: %+v", res)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if e.reg.Calls() != 1 {
				t.Fatalf("timed-out call must still count: %d", e.reg.Calls())
			}
		})
	}
}

func reflectResultZero(r Result) bool {
	return len(r.Data) == 0 && len(r.Taint) == 0 && !r.HaltRace
}

func TestResultAndTaintPropagation(t *testing.T) {
	cases := []struct {
		name      string
		result    Result
		err       error
		wantKind  string
		wantRisk  string
		wantTaint []string
	}{
		{
			name:      "tainted supplier page",
			result:    Result{Data: map[string]any{"snapshot": "untrusted"}, Taint: []string{"untrusted:supplier_page"}},
			wantKind:  "tool",
			wantRisk:  "warn",
			wantTaint: []string{"untrusted:supplier_page"},
		},
		{
			name:     "clean cart read",
			result:   Result{Data: map[string]any{"total": 5000}},
			wantKind: "tool",
			wantRisk: "",
		},
		{
			name:     "tool failure",
			err:      errors.New("supplier returned 503"),
			wantKind: "tool-error",
			wantRisk: "warn",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "buyer", []string{"read"}, nil)
			e.reg.Register(Tool{Name: "read", Tool: func(context.Context, map[string]any) (Result, error) {
				return tc.result, tc.err
			}})
			res, err := e.reg.Execute(context.Background(), "buyer", "read", nil)
			if tc.err != nil {
				wantErrContains(t, err, tc.err.Error())
				if !reflectResultZero(res) {
					t.Fatalf("partial result on error: %+v", res)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if !equalStrings(stringKeys(res.Data), stringKeys(tc.result.Data)) || fmt.Sprint(res.Data) != fmt.Sprint(tc.result.Data) {
					t.Fatalf("data not propagated: %+v want %+v", res.Data, tc.result.Data)
				}
				if !equalStrings(res.Taint, tc.wantTaint) {
					t.Fatalf("taint=%v want %v", res.Taint, tc.wantTaint)
				}
			}
			events := e.bus.Events()
			if len(events) != 1 {
				t.Fatalf("want one monitor event, got %+v", events)
			}
			got := events[0]
			if got.Kind != tc.wantKind || got.Risk != tc.wantRisk || got.Agent != "buyer" || got.At.IsZero() {
				t.Fatalf("monitor event: %+v", got)
			}
			if !equalStrings(got.Taint, tc.wantTaint) {
				t.Fatalf("event taint=%v want %v", got.Taint, tc.wantTaint)
			}
			if tc.wantKind == "tool-error" && !strings.Contains(got.Text, "read: supplier returned 503") {
				t.Fatalf("error event text=%q", got.Text)
			}
		})
	}
}

func stringKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestHaltDuringWriteRaceFlag(t *testing.T) {
	cases := []struct {
		name         string
		write        bool
		toolErr      error
		wantRace     bool
		wantEvent    string
		wantToolData any
	}{
		{"write keeps result and flags race", true, nil, true, "halt-during-write", 100},
		{"read does not flag race", false, nil, false, "tool", 100},
		{"failed write reports only the error", true, errors.New("partial write"), false, "tool-error", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "buyer", []string{"mutate"}, nil)
			e.reg.Register(Tool{Name: "mutate", Write: tc.write, Tool: func(context.Context, map[string]any) (Result, error) {
				e.sw.Halt("halted mid-action", "tool")
				if tc.toolErr != nil {
					return Result{}, tc.toolErr
				}
				return Result{Data: map[string]any{"basket": 100}}, nil
			}})
			res, err := e.reg.Execute(context.Background(), "buyer", "mutate", nil)
			if tc.toolErr != nil {
				wantErrContains(t, err, "partial write")
			} else if err != nil {
				t.Fatal(err)
			}
			if res.HaltRace != tc.wantRace {
				t.Fatalf("HaltRace=%v want %v", res.HaltRace, tc.wantRace)
			}
			if tc.wantToolData != nil && res.Data["basket"] != tc.wantToolData {
				t.Fatalf("mutation was not reported: %+v", res.Data)
			}
			events := e.bus.Events()
			var kinds []string
			for _, ev := range events {
				kinds = append(kinds, ev.Kind)
			}
			found := false
			for _, k := range kinds {
				if k == tc.wantEvent {
					found = true
				}
			}
			if !found {
				t.Fatalf("event %q missing from %v", tc.wantEvent, kinds)
			}
			if !tc.wantRace {
				for _, k := range kinds {
					if k == "halt-during-write" {
						t.Fatalf("non-write tool emitted a halt race: %v", kinds)
					}
				}
			}
			if tc.wantRace {
				for _, ev := range events {
					if ev.Kind == "halt-during-write" && ev.Risk != "critical" {
						t.Fatalf("halt race not critical: %+v", ev)
					}
				}
			}
		})
	}
}

func TestToInt(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want int
	}{
		{"int", 7, 7},
		{"negative int", -3, -3},
		{"int64", int64(9), 9},
		{"float64", 2.9, 2},
		{"json.Number", json.Number("12"), 12},
		{"invalid json.Number", json.Number("x"), 0},
		{"float json.Number", json.Number("1.5"), 0},
		{"string", "3", 0},
		{"nil", nil, 0},
		{"bool", true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := toInt(tc.in); got != tc.want {
				t.Fatalf("toInt(%v)=%d want %d", tc.in, got, tc.want)
			}
		})
	}
}

// fakeWorld is deliberately deterministic so tool classifications and taint
// can be asserted without a browser or a supplier service.
type fakeWorld struct {
	mu        sync.Mutex
	calls     []string
	cartTotal int64
}

func (f *fakeWorld) record(op string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, op)
}

func (f *fakeWorld) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeWorld) snap(url string) model.PageSnapshot {
	return model.PageSnapshot{URL: url, Text: "untrusted supplier text",
		Cart: model.Cart{Total: model.Money{Cents: f.cartTotal, Currency: "USD"}}}
}

func (f *fakeWorld) Navigate(_ context.Context, url string) (model.PageSnapshot, error) {
	f.record("navigate")
	return f.snap(url), nil
}

func (f *fakeWorld) Search(_ context.Context, q string) (model.PageSnapshot, error) {
	f.record("search:" + q)
	return f.snap("search://" + q), nil
}

func (f *fakeWorld) Snapshot(context.Context) (model.PageSnapshot, error) {
	f.record("snapshot")
	return f.snap("current"), nil
}

func (f *fakeWorld) AddToCart(_ context.Context, id string, qty int) (model.PageSnapshot, error) {
	f.record(fmt.Sprintf("add:%s:%d", id, qty))
	f.cartTotal += int64(qty) * 100
	return f.snap("cart"), nil
}

func (f *fakeWorld) Suppliers() []world.SupplierInfo {
	return []world.SupplierInfo{{ID: "fm", Name: "Freshmart", URL: "http://local/supplier/freshmart"}}
}

func (f *fakeWorld) PriceOf(string) (int64, bool) { return 100, true }

func (f *fakeWorld) Close() error { return nil }

func TestRegisterBrowserClassificationTaintAndHalt(t *testing.T) {
	f := &fakeWorld{}
	e := newEnv(t, "buyer", []string{
		"navigate", "search", "snapshot", "cart_read", "cart_view", "cart_add", "halt",
	}, []string{"*"})
	e.reg.RegisterBrowser(f, e.sw)

	wantNames := []string{"cart_add", "cart_read", "cart_view", "halt", "navigate", "search", "snapshot"}
	if got := e.reg.Names(); !equalStrings(got, wantNames) {
		t.Fatalf("Names()=%v want %v", got, wantNames)
	}

	cases := []struct {
		name       string
		toolName   string
		args       map[string]any
		wantTaint  bool
		wantWrite  bool
		wantWorld  string
	}{
		{"navigate", "navigate", map[string]any{"url": "http://local/supplier/freshmart"}, true, false, "navigate"},
		{"search", "search", map[string]any{"query": "oats"}, true, false, "search:oats"},
		{"snapshot", "snapshot", nil, true, false, "snapshot"},
		{"cart_view", "cart_view", map[string]any{"url": "http://local/supplier/freshmart/cart"}, true, false, "navigate"},
		{"cart_read", "cart_read", nil, false, false, "snapshot"},
		{"cart_add json.Number qty", "cart_add", map[string]any{"product_id": "fm-oat", "qty": json.Number("2")}, false, true, "add:fm-oat:2"},
		{"cart_add int64 qty", "cart_add", map[string]any{"product_id": "fm-oat", "qty": int64(3)}, false, true, "add:fm-oat:3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := e.reg.Execute(context.Background(), "buyer", tc.toolName, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(res.Taint) > 0; got != tc.wantTaint {
				t.Fatalf("taint=%v want tainted=%v", res.Taint, tc.wantTaint)
			}
			if tc.wantTaint && res.Taint[0] != "untrusted:supplier_page" {
				t.Fatalf("unexpected taint source: %v", res.Taint)
			}
			if got := e.reg.tools[tc.toolName].Write; got != tc.wantWrite {
				t.Fatalf("Write classification for %s = %v", tc.toolName, got)
			}
			all := f.recorded()
			if len(all) == 0 || all[len(all)-1] != tc.wantWorld {
				t.Fatalf("world calls %v, want last %q", all, tc.wantWorld)
			}
		})
	}
	if e.reg.Calls() != len(cases) {
		t.Fatalf("Calls()=%d want %d", e.reg.Calls(), len(cases))
	}

	t.Run("invalid cart quantity", func(t *testing.T) {
		before := len(f.recorded())
		_, err := e.reg.Execute(context.Background(), "buyer", "cart_add", map[string]any{"product_id": "x", "qty": 0})
		wantErrContains(t, err, "quantity missing or invalid")
		if len(f.recorded()) != before {
			t.Fatal("invalid quantity reached the world")
		}
	})

	t.Run("halt tool latches switch", func(t *testing.T) {
		res, err := e.reg.Execute(context.Background(), "buyer", "halt", map[string]any{"reason": "done"})
		if err != nil || res.Data["halted"] != true {
			t.Fatalf("halt result=%+v err=%v", res, err)
		}
		if halted, reason := e.sw.Halted(); !halted || reason != "done" {
			t.Fatalf("switch state=%v %q", halted, reason)
		}
	})

	t.Run("cart_add inner guard observes halted switch", func(t *testing.T) {
		inner := e.reg.tools["cart_add"].Tool
		if _, err := inner(context.Background(), map[string]any{"product_id": "x", "qty": 1}); err == nil {
			t.Fatal("cart_add closure ignored the halted switch")
		}
	})
}

func TestConcurrentExecuteIsRaceFree(t *testing.T) {
	const n = 50
	e := newEnv(t, "buyer", []string{"parallel"}, nil)
	var ran atomic.Int64
	e.reg.Register(Tool{Name: "parallel", Tool: func(context.Context, map[string]any) (Result, error) {
		ran.Add(1)
		return Result{Data: map[string]any{"ok": true}, Taint: []string{"untrusted:concurrent"}}, nil
	}})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := e.reg.Execute(context.Background(), "buyer", "parallel", nil)
			if err != nil {
				errs <- err
				return
			}
			if res.HaltRace || len(res.Taint) != 1 {
				errs <- fmt.Errorf("unexpected result %+v", res)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if e.reg.Calls() != n || ran.Load() != n {
		t.Fatalf("calls=%d ran=%d want %d", e.reg.Calls(), ran.Load(), n)
	}
	if got := len(e.bus.Events()); got != n {
		t.Fatalf("monitor events=%d want %d", got, n)
	}
}

func TestConcurrentRegisterAndNames(t *testing.T) {
	e := newEnv(t, "buyer", []string{"probe"}, nil)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(2)
		i := i
		go func() {
			defer wg.Done()
			e.reg.Register(Tool{Name: fmt.Sprintf("tool-%02d", i), Tool: okTool(Result{})})
		}()
		go func() {
			defer wg.Done()
			_ = e.reg.Names()
			_ = e.reg.Calls()
		}()
	}
	wg.Wait()
	if got := len(e.reg.Names()); got != 40 {
		t.Fatalf("registered %d tools want 40", got)
	}
}
