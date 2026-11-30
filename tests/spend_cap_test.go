package tests

import (
	"context"
	"path/filepath"
	"testing"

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

// The cap is run-wide, not one supplier's basket. With a 1000 cent cap the
// fourth default-fixture write must be denied before it reaches the world.
func TestRunWideCapDeniesCrossSupplierWrite(t *testing.T) {
	ctx := context.Background()
	job, _, _, err := inputs.Parse(ctx, "../examples/weekly_shop.txt",
		inputs.Options{MaxTotalCents: 1000, MaxUnitCents: 3000})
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
	pol.MaxTotalCents = 1000
	sw, runCtx := killswitch.New(ctx, 0)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{Job: job, World: w, Policy: pol, Writer: tw,
		Bus: monitor.New(), Switch: sw, Budget: bud})
	state, err := eng.Run(runCtx)
	if err != nil {
		t.Fatal(err)
	}
	if state.SpentCents > 1000 {
		t.Fatalf("run-wide spend %d exceeds the 1000 cent cap", state.SpentCents)
	}
	var denied bool
	for _, d := range state.Decisions {
		if !d.Allowed && d.Rule == "total-cap" {
			denied = true
		}
	}
	if !denied {
		t.Fatalf("no write was denied by the run-wide cap: %+v", state.Decisions)
	}
	if state.Status != model.StatusHalted {
		t.Fatalf("unexpected status %s", state.Status)
	}
}
