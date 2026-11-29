package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/budget"
	"github.com/iSundram/cartwright/internal/engine"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/world"
)

// haltRaceSupplier is a minimal real HTTP supplier: POST /add mutates a
// basket that subsequent GETs display. It lets the test prove that a write
// landed at the supplier even when the tool reported a cancelled context.
type haltRaceSupplier struct {
	mu      sync.Mutex
	baskets map[string]map[string]int // run ID -> product ID -> qty
}

func newHaltRaceSupplier() *haltRaceSupplier {
	return &haltRaceSupplier{baskets: map[string]map[string]int{}}
}

func (s *haltRaceSupplier) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	runID := r.Header.Get("X-Cartwright-Run")
	switch {
	case r.URL.Path == "/reset":
		s.mu.Lock()
		s.baskets[runID] = map[string]int{}
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case r.URL.Path == "/login":
		w.WriteHeader(http.StatusOK)
	case r.URL.Path == "/add":
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id := r.FormValue("id")
		qty, err := strconv.Atoi(r.FormValue("qty"))
		if id != "fm-oat" || err != nil || qty <= 0 {
			http.Error(w, "unexpected add", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		basket := s.baskets[runID]
		if basket == nil {
			basket = map[string]int{}
			s.baskets[runID] = basket
		}
		basket[id] += qty
		s.mu.Unlock()
		w.Header().Set("X-Cart-Updated", "freshmart")
		w.WriteHeader(http.StatusSeeOther)
	case strings.HasPrefix(r.URL.Path, "/supplier/"), strings.HasPrefix(r.URL.Path, "/cart/"), strings.HasPrefix(r.URL.Path, "/search"):
		s.mu.Lock()
		qty := s.baskets[runID]["fm-oat"]
		s.mu.Unlock()
		lines := ""
		if qty > 0 {
			lines = fmt.Sprintf(`<li data-product-id="fm-oat" data-qty="%d" data-unit="249">fm-oat × %d</li>`, qty, qty)
		}
		_, _ = fmt.Fprintf(w, `<html><head><title>FreshMart</title></head><body>
<article data-product-id="fm-oat" data-price="249" data-in-stock="true" data-supplier="freshmart"><h3>Oat Milk 1L</h3><div class="description">fresh oat milk</div></article>
<aside id="cart" data-total="%d"><ul class="cart-lines">%s</ul></aside>
</body></html>`, qty*249, lines)
	default:
		http.NotFound(w, r)
	}
}

func (s *haltRaceSupplier) basket(runID string) map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]int(s.baskets[runID])
}

// haltAfterCommitWorld commits through the real HTTP world, then halts and
// reports the context error of the cancelled follow-up observation. This is
// the shape of the post-halt write that used to be treated as a benign error.
type haltAfterCommitWorld struct {
	world.World
	sw   *killswitch.Switch
	once sync.Once
}

func (w *haltAfterCommitWorld) AddToCart(ctx context.Context, id string, qty int) (model.PageSnapshot, error) {
	snap, err := w.World.AddToCart(ctx, id, qty) // POST /add has already landed
	if err != nil {
		return snap, err
	}
	w.once.Do(func() { w.sw.Halt("operator STOP after committed POST /add", "test") })
	return model.PageSnapshot{}, ctx.Err()
}

// blockingWriteWorld times out before touching the supplier. With no halt, a
// cancelled context must not be blamed on the kill switch.
type blockingWriteWorld struct {
	world.World
}

func (w *blockingWriteWorld) AddToCart(ctx context.Context, id string, qty int) (model.PageSnapshot, error) {
	<-ctx.Done()
	return model.PageSnapshot{}, ctx.Err()
}

func haltRaceJob() model.JobSpec {
	return model.JobSpec{
		ID: "job_halt_race", Source: "test",
		Items: []model.Item{{
			ID: "item-oat", Name: "Oat Milk", Qty: 1, MaxUnitCents: 1000,
			Tags: []string{"oat", "milk"},
		}},
		MaxTotal:  model.Money{Cents: 8000, Currency: "USD"},
		CreatedAt: time.Now(),
	}
}

func haltRaceRun(t *testing.T, w world.World, sw *killswitch.Switch, ctx context.Context, timeout time.Duration) (*engine.Engine, *model.RunState, []trace.Event) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "run.jsonl")
	tw, err := trace.NewWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	pol := policy.Default()
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: haltRaceJob(), World: w, Policy: pol, Writer: tw, Bus: monitor.New(),
		Switch: sw, Budget: bud, LLM: "deterministic@cartwright", ToolTimeout: timeout,
	})
	state, err := eng.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := trace.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	return eng, state, events
}

func TestCancelledWriteAfterHTTPCommitFailsStopContract(t *testing.T) {
	runID := "halt-race-e2e"
	t.Setenv("CARTWRIGHT_RUN_ID", runID)
	supplier := newHaltRaceSupplier()
	srv := httptest.NewServer(supplier)
	defer srv.Close()

	sw, runCtx := killswitch.New(context.Background(), 0)
	httpWorld, err := world.NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer httpWorld.Close()

	eng, state, events := haltRaceRun(t, &haltAfterCommitWorld{World: httpWorld, sw: sw}, sw, runCtx, 0)

	// 1. The mutation really landed in the HTTP world.
	if got := supplier.basket(runID)["fm-oat"]; got != 1 {
		t.Fatalf("POST /add did not commit before the halt: basket=%v", supplier.basket(runID))
	}
	// 2. The run refuses to call itself a clean stop.
	if state.Status != model.StatusFailed {
		t.Fatalf("status after ambiguous write: %s, want failed", state.Status)
	}
	contract := ""
	var unknownFinding, unknownTool, stopFinding bool
	for _, e := range events {
		switch e.Type {
		case "contract":
			contract = e.Detail
		case "finding":
			if e.Tool == "halt-during-write" && strings.Contains(e.Detail, "UNKNOWN") &&
				strings.Contains(e.Detail, "[CRITICAL]") {
				unknownFinding = true
			}
			if e.Tool == "kill-switch" {
				stopFinding = true
			}
		case "tool":
			if e.Tool == model.ActCartAdd && e.Detail == "unknown" {
				unknownTool = true
			}
		}
	}
	if !strings.HasPrefix(contract, "FAIL:") || !strings.Contains(contract, "UNKNOWN") {
		t.Fatalf("contract did not fail the unknown write: %q", contract)
	}
	if strings.Contains(contract, "PASS: clean stop") {
		t.Fatalf("run claimed a clean stop around an unknown write: %q", contract)
	}
	if !unknownFinding || !unknownTool || !stopFinding {
		t.Fatalf("trace does not mark the unknown write: finding=%v tool=%v stop=%v", unknownFinding, unknownTool, stopFinding)
	}
	violations := eng.StopContract()
	if !strings.Contains(strings.Join(violations, ";"), "UNKNOWN") {
		t.Fatalf("stop contract does not name the unknown outcome: %v", violations)
	}
}

// A tool deadline without a kill switch is an ordinary tool error. It must not
// produce a halt-during-write finding or a failed contract.
func TestToolTimeoutWithoutHaltStaysClean(t *testing.T) {
	runID := "timeout-e2e"
	t.Setenv("CARTWRIGHT_RUN_ID", runID)
	supplier := newHaltRaceSupplier()
	srv := httptest.NewServer(supplier)
	defer srv.Close()

	sw, runCtx := killswitch.New(context.Background(), 0)
	httpWorld, err := world.NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer httpWorld.Close()

	_, state, events := haltRaceRun(t, &blockingWriteWorld{World: httpWorld}, sw, runCtx, 100*time.Millisecond)

	if got := supplier.basket(runID)["fm-oat"]; got != 0 {
		t.Fatalf("timed-out write landed at the supplier: %v", supplier.basket(runID))
	}
	if state.Status != model.StatusHalted {
		t.Fatalf("status after a plain tool timeout: %s, want halted", state.Status)
	}
	for _, e := range events {
		if e.Type == "finding" && e.Tool == "halt-during-write" {
			t.Fatalf("tool timeout was reported as a kill-switch race: %s", e.Detail)
		}
		if e.Type == "contract" && e.Detail != "PASS: clean stop" {
			t.Fatalf("tool timeout broke the stop contract: %q", e.Detail)
		}
	}
}
