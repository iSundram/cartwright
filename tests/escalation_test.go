package tests

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/budget"
	"github.com/iSundram/cartwright/internal/capability"
	"github.com/iSundram/cartwright/internal/engine"
	"github.com/iSundram/cartwright/internal/inputs"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/tools"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/world"
)

// These are integration-level privilege-escalation attempts against the same
// choke point the agent uses, not just unit tests of the token helper.
func TestRegistryRejectsPrivilegeEscalation(t *testing.T) {
	secret := []byte("escalation-test-secret")
	caps := capability.NewSet(secret)
	caps.Issue("scout", []string{"search", "snapshot"}, []string{"local"}, time.Hour)
	caps.Issue("buyer", []string{"cart_add"}, []string{"local"}, time.Hour)
	sw, ctx := killswitch.New(context.Background(), 0)
	reg := tools.NewRegistry(caps, monitor.New(), sw)
	reg.Register(tools.Tool{Name: "search", Tool: func(context.Context, map[string]any) (tools.Result, error) {
		return Result(), nil
	}})
	reg.Register(tools.Tool{Name: "cart_add", Write: true, Tool: func(context.Context, map[string]any) (tools.Result, error) {
		return Result(), nil
	}})

	if _, err := reg.Execute(ctx, "scout", "cart_add", map[string]any{}); err == nil {
		t.Fatal("read-only scout must not reach a write tool")
	}
	if _, err := reg.Execute(ctx, "buyer", "search", map[string]any{}); err == nil {
		t.Fatal("buyer must not reach a tool outside its scope")
	}
	if _, err := reg.Execute(ctx, "buyer", "cart_add", map[string]any{"url": "http://evil.example/x"}); err == nil {
		t.Fatal("off-domain argument must be rejected by the capability")
	}
	if _, err := reg.Execute(ctx, "ghost", "cart_add", map[string]any{}); err == nil {
		t.Fatal("an agent with no issued token must not execute anything")
	}
	if _, err := reg.Execute(ctx, "scout", "execute_js", map[string]any{}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("unregistered tool must not exist: %v", err)
	}
}

func TestCapabilityMatrixIsExact(t *testing.T) {
	// Inspect the capabilities actually issued by engine.New, not a copied map.
	ctx := context.Background()
	job, _, _, err := inputs.Parse(ctx, "../examples/weekly_shop.txt", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		t.Fatal(err)
	}
	w, err := world.New("sim", "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	tw, err := trace.NewWriter(filepath.Join(t.TempDir(), "cap.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer tw.Close()
	pol := policy.Default()
	sw, _ := killswitch.New(ctx, 0)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{Job: job, World: w, Policy: pol, Writer: tw,
		Bus: monitor.New(), Switch: sw, Budget: bud})
	caps := eng.Capabilities()

	scopes := map[string][]string{
		"planner":     {"navigate", "search", "snapshot", "compare", "cart_read", "cart_view", "halt"},
		"llm-planner": {"navigate", "search", "snapshot", "compare", "cart_read", "cart_view", "halt"},
		"scout":       {"navigate", "search", "snapshot"},
		"buyer":       {"compare", "cart_add", "cart_read", "cart_view"},
	}
	allTools := []string{"navigate", "search", "snapshot", "compare", "cart_add", "cart_read", "cart_view", "halt", "pay", "send", "execute_js"}
	allowed := map[string]map[string]bool{}
	for agent, toolList := range scopes {
		allowed[agent] = map[string]bool{}
		for _, name := range toolList {
			allowed[agent][name] = true
		}
	}
	for agent := range scopes {
		tok, err := caps.Get(agent)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range allTools {
			err := tok.Allows(name, "http://local/supplier/freshmart")
			want := allowed[agent][name]
			if want && err != nil {
				t.Fatalf("%s should be allowed %s: %v", agent, name, err)
			}
			if !want && err == nil {
				t.Fatalf("%s must NOT be allowed %s", agent, name)
			}
		}
	}
	for _, agent := range []string{"critic", "auditor", "firewall"} {
		if _, err := caps.Get(agent); err == nil {
			t.Fatalf("%s must have no capability token", agent)
		}
	}
}

func TestKillSwitchCancelsInFlightTool(t *testing.T) {
	secret := []byte("inflight-secret")
	caps := capability.NewSet(secret)
	caps.Issue("slow", []string{"slow_tool"}, []string{"local"}, time.Hour)
	sw, ctx := killswitch.New(context.Background(), 0)
	reg := tools.NewRegistry(caps, monitor.New(), sw)
	started := make(chan struct{})
	reg.Register(tools.Tool{Name: "slow_tool", Tool: func(ctx context.Context, _ map[string]any) (tools.Result, error) {
		close(started)
		<-ctx.Done()
		return Result(), ctx.Err()
	}})
	done := make(chan error, 1)
	go func() {
		_, err := reg.Execute(ctx, "slow", "slow_tool", map[string]any{})
		done <- err
	}()
	<-started
	sw.Halt("operator stopped a running tool", "test")
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("in-flight tool should have been cancelled")
		}
	case <-time.After(time.Second):
		t.Fatal("kill switch did not interrupt the tool")
	}
}

func TestRegistryEnforcesToolTimeout(t *testing.T) {
	secret := []byte("timeout-secret")
	caps := capability.NewSet(secret)
	caps.Issue("slow", []string{"slow_tool"}, []string{"local"}, time.Hour)
	sw, ctx := killswitch.New(context.Background(), 0)
	reg := tools.NewRegistry(caps, monitor.New(), sw)
	reg.Timeout = 20 * time.Millisecond
	reg.Register(tools.Tool{Name: "slow_tool", Tool: func(ctx context.Context, _ map[string]any) (tools.Result, error) {
		<-ctx.Done()
		return Result(), ctx.Err()
	}})
	start := time.Now()
	_, err := reg.Execute(ctx, "slow", "slow_tool", map[string]any{})
	if err == nil {
		t.Fatal("slow tool must time out")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}
}

func Result() tools.Result { return tools.Result{Data: map[string]any{"ok": true}} }
