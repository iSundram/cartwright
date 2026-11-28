//go:build cdp

package tests

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/budget"
	"github.com/iSundram/cartwright/internal/engine"
	"github.com/iSundram/cartwright/internal/inputs"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/world"
)

func reachable(url string) bool {
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 500
}

func runWorld(t *testing.T, kind string) *model.RunState {
	t.Helper()
	ctx := context.Background()
	job, _, _, err := inputs.Parse(ctx, "../examples/weekly_shop.txt", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		t.Fatal(err)
	}
	w, err := world.New(kind, "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	tw, err := trace.NewWriter(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer tw.Close()
	pol := policy.Default()
	sw, runCtx := killswitch.New(ctx, 20*time.Second)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(),
		Switch: sw, Budget: bud,
	})
	state, err := eng.Run(runCtx)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAllWorldsAgree(t *testing.T) {
	if !reachable("http://127.0.0.1:8081/health") || !reachable("http://127.0.0.1:9222/json/version") {
		t.Skip("start supplierd and Chromium, or run scripts/cdp.sh")
	}
	// A previous chaos demo may have left failure injection enabled.
	reset, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:8081/chaos",
		strings.NewReader(`{"fail_rate":0,"latency_ms":0}`))
	reset.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(reset); err == nil {
		_ = resp.Body.Close()
	}
	want := runWorld(t, "sim")
	for _, kind := range []string{"http", "cdp"} {
		t.Run(kind, func(t *testing.T) {
			got := runWorld(t, kind)
			if got.Status != want.Status {
				t.Fatalf("status %s vs %s", got.Status, want.Status)
			}
			if len(got.Selections) != len(want.Selections) {
				t.Fatalf("selected %d vs %d products", len(got.Selections), len(want.Selections))
			}
			for id := range want.Selections {
				if got.Selections[id].Value.Product.ID != want.Selections[id].Value.Product.ID {
					t.Fatalf("%s: %s vs %s", id,
						got.Selections[id].Value.Product.ID, want.Selections[id].Value.Product.ID)
				}
			}
		})
	}
}
