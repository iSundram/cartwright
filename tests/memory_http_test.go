package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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
	// Untrusted HTML data-price is never a price source. The jump is created
	// by serving two different trusted catalogues across the two runs.
	page := `<html><title>Shop</title><body><article data-product-id="fm-oat" data-in-stock="true" data-supplier="freshmart"><h3>Oat milk</h3><div class="description">clean</div></article><aside id="cart" data-total="0"></aside></body></html>`
	var run atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reset" || r.URL.Path == "/login" {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = fmt.Fprint(w, page)
	}))
	defer srv.Close()
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", srv.URL)

	fixtures := func(price int) string {
		t.Helper()
		dir := t.TempDir()
		blob, err := os.ReadFile("../internal/world/fixtures/freshmart.json")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			URL       string `json:"url"`
			Products  []struct {
				ID         string `json:"id"`
				Name       string `json:"name"`
				PriceCents int    `json:"price_cents"`
				InStock    bool   `json:"in_stock"`
				Tags       []string `json:"tags"`
				Selector   string `json:"selector"`
				Raw        string `json:"raw"`
			} `json:"products"`
		}
		if err := json.Unmarshal(blob, &doc); err != nil {
			t.Fatal(err)
		}
		for i := range doc.Products {
			if doc.Products[i].ID == "fm-oat" {
				doc.Products[i].PriceCents = price
			}
		}
		out, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "freshmart.json"), out, 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	cheap, expensive := fixtures(100), fixtures(200)

	job, _, _, err := inputs.Parse(context.Background(), "../examples/weekly_shop.txt", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		t.Fatal(err)
	}
	job.Items = job.Items[:1]
	memoryPath := filepath.Join(t.TempDir(), "prices.json")

	execute := func(fixtureDir string) *model.RunState {
		t.Helper()
		run.Add(1)
		w, err := world.New("http", fixtureDir)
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

	first := execute(cheap)
	for _, f := range first.Findings {
		if f.Kind == "price-jump" {
			t.Fatal("first run should establish a baseline")
		}
	}
	second := execute(expensive)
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
