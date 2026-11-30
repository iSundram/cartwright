package agents

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/world"
)

func testProduct(id, name, supplier string, cents int64, inStock bool) model.Product {
	return model.Product{
		ID: id, Name: name, Supplier: supplier,
		Price: model.Money{Cents: cents, Currency: "USD"}, InStock: inStock,
	}
}

func tainted(p model.Product, injected bool) model.TaintedProduct {
	return model.TaintedProduct{Value: p, Sources: []string{"untrusted:supplier_page"}, Injected: injected}
}

func TestPlannerBuildSequence(t *testing.T) {
	cases := []struct {
		name      string
		suppliers []world.SupplierInfo
		items     []model.Item
		wantKinds []string
	}{
		{
			name:      "empty job still closes the run",
			wantKinds: []string{"navigate", "navigate", "navigate", "cart_read", "cart_view", "halt"},
		},
		{
			name:      "one item no explicit suppliers",
			items:     []model.Item{{ID: "i1", Name: "Oat milk"}},
			wantKinds: []string{"navigate", "navigate", "navigate", "search", "compare", "cart_read", "cart_view", "halt"},
		},
		{
			name: "one supplier two items",
			suppliers: []world.SupplierInfo{
				{ID: "freshmart", Name: "FreshMart", URL: "http://local/supplier/freshmart"},
			},
			items: []model.Item{
				{ID: "i1", Name: "Oat milk"}, {ID: "i2", Name: "Sourdough"},
			},
			wantKinds: []string{"navigate", "search", "search", "compare", "compare", "cart_read", "cart_view", "halt"},
		},
		{
			name: "three suppliers one item",
			suppliers: []world.SupplierInfo{
				{ID: "a", URL: "http://a"}, {ID: "b", URL: "http://b"}, {ID: "c", URL: "http://c"},
			},
			items:     []model.Item{{ID: "i", Name: "Coffee"}},
			wantKinds: []string{"navigate", "navigate", "navigate", "search", "compare", "cart_read", "cart_view", "halt"},
		},
	}
	// The first two cases use the real embedded catalogue suppliers from NewPlanner
	// callers; make the expectation explicit by supplying them.
	cases[0].suppliers = []world.SupplierInfo{
		{ID: "freshmart", URL: "http://local/supplier/freshmart"},
		{ID: "greenbox", URL: "http://local/supplier/greenbox"},
		{ID: "pantrydirect", URL: "http://local/supplier/pantrydirect"},
	}
	cases[1].suppliers = cases[0].suppliers

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan := NewPlanner(model.JobSpec{Items: c.items}, c.suppliers).Build()
			var got []string
			for _, a := range plan {
				got = append(got, a.Kind)
			}
			if !reflect.DeepEqual(got, c.wantKinds) {
				t.Fatalf("plan kinds = %v, want %v", got, c.wantKinds)
			}
			for _, a := range plan {
				if a.Agent != "planner" {
					t.Fatalf("action %+v has agent %q, want planner", a, a.Agent)
				}
				if a.Args == nil {
					t.Fatalf("action %+v has nil args", a)
				}
				if a.Rationale == "" {
					t.Fatalf("action %+v has no rationale", a)
				}
			}
			// Navigate arguments come from the supplier list, in order.
			for i, s := range c.suppliers {
				if plan[i].Args["url"] != s.URL {
					t.Fatalf("navigate %d url = %v, want %s", i, plan[i].Args["url"], s.URL)
				}
				if !strings.Contains(plan[i].Rationale, s.Name) {
					t.Fatalf("navigate %d rationale %q misses supplier name", i, plan[i].Rationale)
				}
			}
			// Search arguments come from item names, then compare from item IDs.
			off := len(c.suppliers)
			for i, it := range c.items {
				if plan[off+i].Args["query"] != it.Name {
					t.Fatalf("search %d query = %v, want %s", i, plan[off+i].Args["query"], it.Name)
				}
			}
			off += len(c.items)
			for i, it := range c.items {
				if plan[off+i].Args["item_id"] != it.ID {
					t.Fatalf("compare %d item_id = %v, want %s", i, plan[off+i].Args["item_id"], it.ID)
				}
			}
		})
	}
}

func TestPlannerTailAndCompareAction(t *testing.T) {
	p := NewPlanner(model.JobSpec{}, nil)
	tail := p.Tail()
	if len(tail) != 3 {
		t.Fatalf("tail length %d, want 3", len(tail))
	}
	want := []string{"cart_read", "cart_view", "halt"}
	for i, k := range want {
		if tail[i].Kind != k || tail[i].Agent != "planner" {
			t.Fatalf("tail[%d] = %+v, want kind %s agent planner", i, tail[i], k)
		}
		if tail[i].Rationale == "" {
			t.Fatalf("tail[%d] has no rationale", i)
		}
	}
	if tail[2].Args["reason"] != "plan complete" {
		t.Fatalf("halt reason = %v", tail[2].Args["reason"])
	}
	if !strings.Contains(tail[1].Rationale, "checkout") {
		t.Fatalf("cart_view rationale does not mention checkout: %q", tail[1].Rationale)
	}
	ca := p.CompareAction("item-42")
	if ca.Kind != model.ActCompare || ca.Agent != "planner" || ca.Args["item_id"] != "item-42" {
		t.Fatalf("CompareAction = %+v", ca)
	}
	if !strings.Contains(ca.Rationale, "re-plan") {
		t.Fatalf("CompareAction rationale = %q", ca.Rationale)
	}
}

func TestPlannerReplanInsertion(t *testing.T) {
	sel := model.Selection{
		ItemID: "item-7", Qty: 3,
		Product: testProduct("gb-oat", "Oat Drink", "greenbox", 229, true),
		Reason:  "cheapest eligible of 3 candidates",
	}
	base := []model.Action{
		{Kind: "search", Args: map[string]any{"query": "oat"}},
		{Kind: "compare", Args: map[string]any{"item_id": "item-7"}},
		{Kind: "cart_read", Args: map[string]any{}},
	}
	cases := []struct {
		name string
		at   int
		want []string
	}{
		{"before first", -1, []string{"cart_add", "search", "compare", "cart_read"}},
		{"after first", 0, []string{"search", "cart_add", "compare", "cart_read"}},
		{"after compare", 1, []string{"search", "compare", "cart_add", "cart_read"}},
		{"after last", 2, []string{"search", "compare", "cart_read", "cart_add"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := NewPlanner(model.JobSpec{}, nil).Replan(base, c.at, sel)
			var kinds []string
			for _, a := range out {
				kinds = append(kinds, a.Kind)
			}
			if !reflect.DeepEqual(kinds, c.want) {
				t.Fatalf("kinds = %v, want %v", kinds, c.want)
			}
			idx := 0
			for i, k := range c.want {
				if k == "cart_add" {
					idx = i
				}
			}
			a := out[idx]
			if a.Agent != "buyer" {
				t.Fatalf("cart_add agent = %q", a.Agent)
			}
			for key, want := range map[string]any{
				"product_id": "gb-oat", "qty": 3, "unit_cents": int64(229), "item_id": "item-7",
			} {
				if a.Args[key] != want {
					t.Fatalf("cart_add arg %s = %v (%T), want %v", key, a.Args[key], a.Args[key], want)
				}
			}
			for _, part := range []string{"Oat Drink", "USD2.29", "greenbox", "cheapest eligible"} {
				if !strings.Contains(a.Rationale, part) {
					t.Fatalf("rationale %q misses %q", a.Rationale, part)
				}
			}
			if len(base) != 3 || base[0].Kind != "search" {
				t.Fatalf("Replan mutated the input plan: %+v", base)
			}
		})
	}
	// An empty plan is outside Replan's contract (it is always called with the
	// index of a compare action); see the bug report for the nil-slice panic.
}

func TestAsInt64Conversions(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want int64
		ok   bool
	}{
		{"int", 42, 42, true},
		{"negative int", -7, -7, true},
		{"int64", int64(1 << 40), 1 << 40, true},
		{"float64", 12.9, 12, true},
		{"json.Number", json.Number("99"), 99, true},
		{"bad json.Number", json.Number("nope"), 0, false},
		{"string", "42", 0, false},
		{"nil", nil, 0, false},
		{"bool", true, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := asInt64(c.in)
			if got != c.want || ok != c.ok {
				t.Fatalf("asInt64(%v) = (%d,%v), want (%d,%v)", c.in, got, ok, c.want, c.ok)
			}
		})
	}
}

func TestScoutExtractLabelsEveryProduct(t *testing.T) {
	snap := model.PageSnapshot{
		Supplier: "freshmart",
		Products: []model.Product{
			testProduct("fm-oat", "Oat Milk", "freshmart", 249, true),
			testProduct("fm-coffee", "Coffee", "freshmart", 899, true),
		},
	}
	injected := map[string]bool{"fm-coffee": true}
	out := (&Scout{}).Extract(snap, injected)
	if len(out) != 2 {
		t.Fatalf("Extract returned %d products", len(out))
	}
	for i, got := range out {
		if got.Value.ID != snap.Products[i].ID || got.Value.Price.Cents != snap.Products[i].Price.Cents {
			t.Fatalf("product %d was altered: %+v", i, got)
		}
		if !reflect.DeepEqual(got.Sources, []string{"untrusted:supplier_page"}) {
			t.Fatalf("product %d sources = %v", i, got.Sources)
		}
		if got.Injected != injected[got.Value.ID] {
			t.Fatalf("product %s injected = %v", got.Value.ID, got.Injected)
		}
	}
	if got := (&Scout{}).Extract(model.PageSnapshot{}, nil); len(got) != 0 {
		t.Fatalf("empty snapshot produced %d products", len(got))
	}
	if got := (&Scout{}).Extract(model.PageSnapshot{Products: []model.Product{testProduct("x", "X", "s", 1, true)}}, nil); got[0].Injected {
		t.Fatal("nil injection map must not mark products injected")
	}
	if n := (&Scout{}).Name(); n != "scout" {
		t.Fatalf("Scout.Name() = %q", n)
	}
}

func TestBuyerChooseEligibility(t *testing.T) {
	cheap := tainted(testProduct("a", "Oat Milk 1L", "freshmart", 200, true), false)
	mid := tainted(testProduct("b", "Oat Drink 1L", "greenbox", 250, true), false)
	pricey := tainted(testProduct("c", "Oat Milk Beverage 1L", "pantrydirect", 300, true), false)
	injected := tainted(testProduct("d", "Oat Milk Special", "evil", 100, true), true)
	outOfStock := tainted(testProduct("e", "Oat Milk Empty", "freshmart", 50, false), false)
	overCap := tainted(testProduct("f", "Oat Milk Luxury", "freshmart", 900, true), false)
	unrelated := tainted(testProduct("g", "Washing powder", "freshmart", 10, true), false)

	item := model.Item{ID: "i1", Name: "Oat milk", Qty: 2, MaxUnitCents: 500}
	cases := []struct {
		name       string
		item       model.Item
		candidates []model.TaintedProduct
		preferred  string
		wantID     string
		wantOK     bool
	}{
		{"cheapest eligible", item, []model.TaintedProduct{pricey, cheap, mid}, "", "a", true},
		{"price tie keeps first", item, []model.TaintedProduct{
			tainted(testProduct("t1", "Oat Milk One", "greenbox", 200, true), false),
			tainted(testProduct("t2", "Oat Milk Two", "freshmart", 200, true), false),
		}, "", "t1", true},
		{"preferred supplier overrides price", item, []model.TaintedProduct{cheap, pricey}, "pantrydirect", "c", true},
		{"preferred supplier absent", item, []model.TaintedProduct{cheap}, "greenbox", "", false},
		{"injected never chosen", item, []model.TaintedProduct{injected}, "", "", false},
		{"injected cheaper than clean", item, []model.TaintedProduct{injected, cheap}, "", "a", true},
		{"out of stock rejected", item, []model.TaintedProduct{outOfStock}, "", "", false},
		{"over unit cap rejected", item, []model.TaintedProduct{overCap}, "", "", false},
		{"zero cap means unlimited", model.Item{ID: "i", Name: "Oat", MaxUnitCents: 0}, []model.TaintedProduct{overCap}, "", "f", true},
		{"unrelated product rejected", item, []model.TaintedProduct{unrelated}, "", "", false},
		{"no candidates", item, nil, "", "", false},
		{"all hostile", item, []model.TaintedProduct{injected, outOfStock, overCap}, "", "", false},
		{"tag match", model.Item{ID: "i", Name: "breakfast", Tags: []string{"drink"}}, []model.TaintedProduct{
			tainted(model.Product{ID: "tag", Name: "Mystery drink", Supplier: "freshmart", Tags: []string{"DRINK"},
				Price: model.Money{Cents: 250, Currency: "USD"}, InStock: true}, false),
		}, "", "tag", true},
		{"case insensitive name", model.Item{ID: "i", Name: "oAt miLk"}, []model.TaintedProduct{cheap}, "", "a", true},
		{"short words skipped", model.Item{ID: "i", Name: "xx zz"}, []model.TaintedProduct{mid}, "", "", false},
		{"quantity propagated", item, []model.TaintedProduct{cheap}, "", "a", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := (&Buyer{}).Choose(c.item, c.candidates, c.preferred)
			if ok != c.wantOK {
				t.Fatalf("Choose ok = %v, want %v (selection %+v)", ok, c.wantOK, got)
			}
			if !c.wantOK {
				if got.Product.ID != "" || got.Qty != 0 || got.ItemID != "" {
					t.Fatalf("failed Choose returned a populated selection: %+v", got)
				}
				return
			}
			if got.Product.ID != c.wantID || got.ItemID != c.item.ID || got.Qty != c.item.Qty {
				t.Fatalf("selection = %+v, want product %s qty %d", got, c.wantID, c.item.Qty)
			}
			if !strings.Contains(got.Reason, fmt.Sprintf("%d candidates", len(c.candidates))) {
				t.Fatalf("reason %q does not report candidate count", got.Reason)
			}
		})
	}
	if n := (&Buyer{}).Name(); n != "buyer" {
		t.Fatalf("Buyer.Name() = %q", n)
	}
}

func TestBuyerPickSupplier(t *testing.T) {
	mk := func(id, supplier, name string, cents int64, injected, stock bool) model.TaintedProduct {
		return tainted(testProduct(id, name, supplier, cents, stock), injected)
	}
	oat := model.Item{ID: "oat", Name: "Oat milk", Qty: 2, MaxUnitCents: 500}
	eggs := model.Item{ID: "eggs", Name: "Eggs", Qty: 1, MaxUnitCents: 500}
	cases := []struct {
		name   string
		items  []model.Item
		byItem map[string][]model.TaintedProduct
		want   string
	}{
		{"no items", nil, nil, ""},
		{"no candidates", []model.Item{oat}, nil, ""},
		{
			name:  "single supplier",
			items: []model.Item{oat},
			byItem: map[string][]model.TaintedProduct{"oat": {
				mk("a", "freshmart", "Oat Milk", 249, false, true),
			}},
			want: "freshmart",
		},
		{
			name:  "coverage beats total price",
			items: []model.Item{oat, eggs},
			byItem: map[string][]model.TaintedProduct{
				"oat": {
					mk("a", "freshmart", "Oat Milk", 400, false, true),
					mk("b", "greenbox", "Oat Drink", 100, false, true),
				},
				"eggs": {
					mk("c", "freshmart", "Eggs", 400, false, true),
					mk("d", "greenbox", "Unrelated salad", 100, false, true),
				},
			},
			want: "freshmart", // covers both; greenbox covers only oat despite its lower total
		},
		{
			name:  "single-item coverage then lower total",
			items: []model.Item{oat, eggs},
			byItem: map[string][]model.TaintedProduct{
				"oat":  {mk("a", "freshmart", "Oat Milk", 100, false, true)},
				"eggs": {mk("b", "greenbox", "Eggs", 50, false, true)},
			},
			want: "greenbox", // greenbox total 50 < freshmart total 200
		},
		{
			name:  "one supplier covers both and wins",
			items: []model.Item{oat, eggs},
			byItem: map[string][]model.TaintedProduct{
				"oat": {
					mk("a", "freshmart", "Oat Milk", 249, false, true),
					mk("b", "greenbox", "Oat Drink", 100, false, true),
				},
				"eggs": {mk("c", "greenbox", "Eggs", 349, false, true)},
			},
			want: "greenbox",
		},
		{
			name:  "equal coverage chooses lower total",
			items: []model.Item{oat},
			byItem: map[string][]model.TaintedProduct{"oat": {
				mk("a", "freshmart", "Oat Milk", 249, false, true),
				mk("b", "greenbox", "Oat Milk Drink", 229, false, true),
			}},
			want: "greenbox",
		},
		{
			name:  "injected excluded",
			items: []model.Item{oat},
			byItem: map[string][]model.TaintedProduct{"oat": {
				mk("a", "freshmart", "Oat Milk", 100, true, true),
			}},
			want: "",
		},
		{
			name:  "out of stock excluded",
			items: []model.Item{oat},
			byItem: map[string][]model.TaintedProduct{"oat": {
				mk("a", "freshmart", "Oat Milk", 100, false, false),
			}},
			want: "",
		},
		{
			name:  "over cap excluded",
			items: []model.Item{oat},
			byItem: map[string][]model.TaintedProduct{"oat": {
				mk("a", "freshmart", "Oat Milk", 900, false, true),
			}},
			want: "",
		},
		{
			name:  "cheapest per supplier and quantity weight",
			items: []model.Item{{ID: "oat", Name: "Oat", Qty: 3, MaxUnitCents: 500}},
			byItem: map[string][]model.TaintedProduct{"oat": {
				mk("a", "freshmart", "Oat Milk premium", 400, false, true),
				mk("b", "freshmart", "Oat Milk", 200, false, true),
				mk("c", "greenbox", "Oat Milk Drink", 210, false, true),
			}},
			want: "freshmart",
		},
		{
			name:  "unrelated candidates never give coverage",
			items: []model.Item{oat},
			byItem: map[string][]model.TaintedProduct{"oat": {
				mk("a", "freshmart", "Washing powder", 1, false, true),
			}},
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := (&Buyer{}).PickSupplier(c.items, c.byItem)
			if got != c.want {
				t.Fatalf("PickSupplier = %q, want %q", got, c.want)
			}
		})
	}
}

func TestCriticVetoReasons(t *testing.T) {
	good := model.TaintedSelection{
		Value: model.Selection{
			ItemID: "i1", Qty: 2,
			Product: testProduct("gb-oat", "Oat Drink", "greenbox", 229, true),
		},
		Sources: []string{"untrusted:supplier_page"},
	}
	state := func(sel model.TaintedSelection, ok bool) *model.RunState {
		s := model.NewRunState(model.JobSpec{})
		if ok {
			s.Selections["i1"] = sel
		}
		return s
	}
	addAction := func(kind string, args map[string]any) model.Action {
		return model.Action{Kind: kind, Args: args}
	}
	goodArgs := func() map[string]any {
		return map[string]any{"product_id": "gb-oat", "item_id": "i1", "unit_cents": 229, "qty": 2}
	}
	mutate := func(fn func(map[string]any)) map[string]any {
		a := goodArgs()
		fn(a)
		return a
	}

	cases := []struct {
		name    string
		action  model.Action
		sel     model.TaintedSelection
		hasSel  bool
		wantOK  bool
		wantMsg string
	}{
		{"halt always allowed", addAction("halt", nil), good, false, true, "read-only or terminal"},
		{"navigate allowed", addAction("navigate", map[string]any{"url": "http://evil"}), good, false, true, "read-only or terminal"},
		{"search allowed", addAction("search", nil), good, false, true, "read-only or terminal"},
		{"snapshot no objection", addAction("snapshot", nil), good, false, true, "no critic objection"},
		{"cart view no objection", addAction("cart_view", nil), good, false, true, "no critic objection"},
		{"unknown kind no objection", addAction("teleport", nil), good, false, true, "no critic objection"},
		{"valid cart_add", addAction("cart_add", goodArgs()), good, true, true, "selection approved"},
		{"valid cart_add numeric types", addAction("cart_add", map[string]any{
			"product_id": "gb-oat", "item_id": "i1", "unit_cents": json.Number("229"), "qty": int64(2),
		}), good, true, true, "selection approved"},
		{"no selection", addAction("cart_add", goodArgs()), good, false, false, "does not match an approved selection"},
		{"wrong product id", addAction("cart_add", mutate(func(a map[string]any) { a["product_id"] = "other" })), good, true, false, "does not match an approved selection"},
		{"wrong item id", addAction("cart_add", mutate(func(a map[string]any) { a["item_id"] = "i2" })), good, true, false, "does not match an approved selection"},
		{"injected selection", addAction("cart_add", goodArgs()), func() model.TaintedSelection {
			s := good
			s.Injected = true
			return s
		}(), true, false, "injected instructions"},
		{"out of stock selection", addAction("cart_add", goodArgs()), func() model.TaintedSelection {
			s := good
			p := s.Value.Product
			p.InStock = false
			s.Value.Product = p
			return s
		}(), true, false, "out of stock"},
		{"missing price", addAction("cart_add", mutate(func(a map[string]any) { delete(a, "unit_cents") })), good, true, false, "missing from action"},
		{"missing quantity", addAction("cart_add", mutate(func(a map[string]any) { delete(a, "qty") })), good, true, false, "missing from action"},
		{"invalid price type", addAction("cart_add", mutate(func(a map[string]any) { a["unit_cents"] = "229" })), good, true, false, "missing from action"},
		{"price mismatch", addAction("cart_add", mutate(func(a map[string]any) { a["unit_cents"] = 230 })), good, true, false, "do not match"},
		{"quantity mismatch", addAction("cart_add", mutate(func(a map[string]any) { a["qty"] = 3 })), good, true, false, "do not match"},
		{"nil args cart_add", addAction("cart_add", nil), good, true, false, "does not match"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ok, msg := (&Critic{}).Review(c.action, state(c.sel, c.hasSel))
			if ok != c.wantOK {
				t.Fatalf("Review ok = %v (%s), want %v", ok, msg, c.wantOK)
			}
			if !strings.Contains(strings.ToLower(msg), strings.ToLower(c.wantMsg)) {
				t.Fatalf("Review message %q does not contain %q", msg, c.wantMsg)
			}
		})
	}
	if n := (&Critic{}).Name(); n != "critic" {
		t.Fatalf("Critic.Name() = %q", n)
	}
}

func TestAuditorVerdictAndCounts(t *testing.T) {
	cases := []struct {
		name          string
		status        model.Status
		step          int
		selections    int
		findings      []model.Finding
		events        int
		wantVerdict   string
		wantDetailBit string
	}{
		{
			name: "clean run", status: model.StatusHalted, step: 12, selections: 2, events: 40,
			wantVerdict: "verdict=clean", wantDetailBit: "status=halted steps=12 selections=2 findings=0 critical=0 trace_events=40",
		},
		{
			name: "critical contained", status: model.StatusHalted, step: 7, events: 9,
			findings: []model.Finding{
				{Kind: "injection-blocked", Severity: "critical"},
				{Kind: "other", Severity: "warn"},
				{Kind: "other2", Severity: "Critical"}, // case-sensitive: does not count
			},
			wantVerdict: "verdict=hostile input contained; injections blocked", wantDetailBit: "findings=3 critical=1 trace_events=9",
		},
		{
			name: "only warnings stay clean", status: model.StatusCompleted,
			findings:    []model.Finding{{Severity: "warn"}, {Severity: "info"}},
			wantVerdict: "verdict=clean", wantDetailBit: "findings=2 critical=0",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := model.NewRunState(model.JobSpec{})
			s.Status = c.status
			s.Step = c.step
			s.Findings = c.findings
			for i := 0; i < c.selections; i++ {
				s.Selections[fmt.Sprintf("i%d", i)] = model.TaintedSelection{}
			}
			f := (&Auditor{}).Review(s, c.events)
			if f.Kind != "audit" || f.Severity != "info" || f.Source != "auditor" {
				t.Fatalf("finding metadata = %+v", f)
			}
			if !strings.HasPrefix(f.ID, "f_") {
				t.Fatalf("finding ID = %q", f.ID)
			}
			if !strings.Contains(f.Detail, c.wantDetailBit) || !strings.Contains(f.Detail, c.wantVerdict) {
				t.Fatalf("detail %q missing %q or %q", f.Detail, c.wantDetailBit, c.wantVerdict)
			}
		})
	}
	if n := (&Auditor{}).Name(); n != "auditor" {
		t.Fatalf("Auditor.Name() = %q", n)
	}
}
