package tests

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/monitor"
)

func TestDashboardHaltIsGlobalLatch(t *testing.T) {
	bus := monitor.New()
	if h, _ := bus.HaltedAll(); h {
		t.Fatal("fresh bus should not be halted")
	}
	bus.HaltAll("operator")
	if h, reason := bus.HaltedAll(); !h || reason != "operator" {
		t.Fatalf("latch missing: %v %q", h, reason)
	}
	if bus.RunContext().Err() == nil {
		t.Fatal("latch must cancel the parent context for all future runs")
	}
}

// A STOP must remain visible after a run's per-run switch has been swapped
// back out. Otherwise a judge reloading the dashboard sees "running" after a
// real mid-run halt.
func TestDashboardStateSurvivesSwitchReset(t *testing.T) {
	bus := monitor.New()
	root, _ := killswitch.New(context.Background(), 0)
	runSwitch, _ := killswitch.New(context.Background(), 0)
	bus.SetSwitch(runSwitch)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = bus.ServeOn(l, root) }()
	defer l.Close()
	time.Sleep(20 * time.Millisecond)
	resp, err := http.Post("http://"+l.Addr().String()+"/halt", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// Simulate the run finishing and the lab resetting to the root switch.
	bus.SetSwitch(root)
	stateResp, err := http.Get("http://" + l.Addr().String() + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer stateResp.Body.Close()
	b, _ := io.ReadAll(stateResp.Body)
	var state struct {
		Halted bool   `json:"halted"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	if !state.Halted || state.Reason == "" {
		t.Fatalf("dashboard lost the latched STOP after switch reset: %s", b)
	}
}
