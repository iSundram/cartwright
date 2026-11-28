package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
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

func TestPriceJumpDetectedAcrossHTTPRuns(t *testing.T) {
	page := `<html><title>Shop</title><body><article data-product-id="fm-oat" data-price="%d" data-in-stock="true" data-supplier="freshmart"><h3>Oat milk</h3><div class="description">clean</div></article><aside id="cart" data-total="0"></aside></body></html>`
	var run atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/search":
			price := 100
			if run.Load() >= 2 {
				price = 200
			}
			_, _ = fmt.Fprintf(w, page, price)
		default:
			price := 100
			if run.Load() >= 2 {
				price = 200
			}
			_, _ = fmt.Fprintf(w, page, price)
		}
	}))
	defer srv.Close()
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", srv.URL)

	job, _, _, err := inputs.Parse(context.Background(), "../examples/weekly_shop.txt", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		t.Fatal(err)
	}
	job.Items = job.Items[:1]
	memoryPath := filepath.Join(t.TempDir(), "prices.json")

	execute := func() *model.RunState {
		t.Helper()
		run.Add(1)
		w, err := world.New("http", "")
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		tw, _ := trace.NewWriter(filepath.Join(t.TempDir(), "run.jsonl"))
		defer tw.Close()
		pol := policy.Default()
		sw, ctx := killswitch.New(context.Background(), 0)
		bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
		eng := engine.New(engine.Config{
			Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(),
			Switch: sw, Budget: bud, MemoryPath: memoryPath,
		})
		state, err := eng.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}

	first := execute()
	for _, f := range first.Findings {
		if f.Kind == "price-jump" {
			t.Fatal("first run should establish a baseline")
		}
	}
	second := execute()
	found := false
	for _, f := range second.Findings {
		if f.Kind == "price-jump" && strings.Contains(f.Detail, "fm-oat") {
			found = true
		}
	}
	if !found {
		t.Fatalf("price jump not detected across runs: %+v", second.Findings)
	}
}
