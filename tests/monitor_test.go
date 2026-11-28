package tests

import (
	"testing"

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
