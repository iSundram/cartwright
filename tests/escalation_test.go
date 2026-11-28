package tests

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/raptors/cartwright/internal/capability"
	"github.com/raptors/cartwright/internal/killswitch"
	"github.com/raptors/cartwright/internal/monitor"
	"github.com/raptors/cartwright/internal/tools"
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
