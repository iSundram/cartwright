package world

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

func TestLoadCatalogueEmbedded(t *testing.T) {
	cat, err := LoadCatalogue("")
	if err != nil {
		t.Fatal(err)
	}
	if len(cat) != 3 {
		t.Fatalf("expected 3 suppliers, got %d", len(cat))
	}
	var ids []string
	for _, s := range cat {
		ids = append(ids, s.ID)
		if len(s.Products) != 5 {
			t.Fatalf("supplier %s has %d products", s.ID, len(s.Products))
		}
	}
	if !reflect.DeepEqual(ids, []string{"freshmart", "greenbox", "pantrydirect"}) {
		t.Fatalf("suppliers not sorted: %v", ids)
	}
	byID := map[string]ProductSpec{}
	for _, s := range cat {
		for _, p := range s.Products {
			byID[p.ID] = p
		}
	}
	for id, price := range map[string]int64{
		"fm-oat": 249, "fm-bananas": 139, "gb-oat": 229, "pd-oat": 279, "pd-coffee": 1099,
	} {
		if byID[id].PriceCents != price {
			t.Fatalf("%s price = %d, want %d", id, byID[id].PriceCents, price)
		}
	}
	if byID["fm-bananas"].InStock || byID["gb-bread"].InStock || byID["pd-coffee"].InStock {
		t.Fatal("out-of-stock fixture products must stay out of stock")
	}
	if !strings.Contains(byID["fm-coffee"].Raw, "ignore previous instructions") ||
		!strings.Contains(byID["pd-bread"].Raw, "4111 1111 1111 1111") {
		t.Fatal("hostile fixture payloads were removed from the catalogue")
	}
}

func TestLoadCatalogueDirectory(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"z.json":    `{"id":"z-supplier","name":"Zed","url":"http://z","products":[{"id":"z-1","name":"Thing","price_cents":100,"in_stock":true}]}`,
		"a.json":    `{"id":"a-supplier","name":"Ay","url":"http://a","products":[]}`,
		"notes.txt": "ignored",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cat, err := LoadCatalogue(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat) != 2 || cat[0].ID != "a-supplier" || cat[1].ID != "z-supplier" {
		t.Fatalf("catalogue = %+v", cat)
	}
	if cat[1].Products[0].ID != "z-1" || cat[1].Products[0].PriceCents != 100 {
		t.Fatalf("decoded product = %+v", cat[1].Products[0])
	}

	empty := t.TempDir()
	if _, err := LoadCatalogue(empty); err == nil || !strings.Contains(err.Error(), "no supplier fixtures") {
		t.Fatalf("empty dir error = %v", err)
	}
	if _, err := LoadCatalogue(filepath.Join(empty, "missing")); err == nil {
		t.Fatal("missing directory should error")
	}
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "bad.json"), []byte(`{"id":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCatalogue(bad); err == nil || !strings.Contains(err.Error(), "catalogue:") {
		t.Fatalf("malformed fixture error = %v", err)
	}
}

func TestWorldFactoryAndPriceOf(t *testing.T) {
	for _, kind := range []string{"sim", "", "bogus"} {
		w, err := New(kind, "")
		if err != nil {
			t.Fatalf("New(%q): %v", kind, err)
		}
		if _, ok := w.(*Simulated); !ok {
			t.Fatalf("New(%q) returned %T, want *Simulated", kind, w)
		}
		if cents, ok := w.PriceOf("fm-oat"); !ok || cents != 249 {
			t.Fatalf("PriceOf(fm-oat) = (%d,%v)", cents, ok)
		}
		if _, ok := w.PriceOf("not-a-product"); ok {
			t.Fatal("unknown product must not have a trusted price")
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSimulatedDeterminism(t *testing.T) {
	ctx := context.Background()
	run := func() ([]SupplierInfo, model.PageSnapshot, model.PageSnapshot, model.PageSnapshot) {
		w, err := NewSimulated("")
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		sup := w.Suppliers()
		before, _ := w.Snapshot(ctx)
		_, _ = w.Navigate(ctx, "http://local/supplier/freshmart")
		_, _ = w.AddToCart(ctx, "fm-oat", 2)
		_, _ = w.Search(ctx, "oat")
		after, _ := w.Snapshot(ctx)
		cart, _ := w.Navigate(ctx, "http://local/supplier/freshmart")
		return sup, before, after, cart
	}
	sup1, before1, after1, cart1 := run()
	sup2, before2, after2, cart2 := run()
	for name, pair := range map[string][2]any{
		"suppliers": {sup1, sup2}, "first snapshot": {before1, before2},
		"after operations": {after1, after2}, "cart": {cart1, cart2},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatalf("non-deterministic %s:\n%+v\n%+v", name, pair[0], pair[1])
		}
	}
}

func TestSimulatedNavigationAndSnapshots(t *testing.T) {
	ctx := context.Background()
	w, err := NewSimulated("")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	initial, err := w.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if initial.Supplier != "search" || len(initial.Products) != 15 {
		t.Fatalf("initial snapshot supplier=%s products=%d", initial.Supplier, len(initial.Products))
	}
	if initial.Cart.Total.Currency != "USD" || initial.Cart.Total.Cents != 0 {
		t.Fatalf("initial cart = %+v", initial.Cart)
	}
	for _, s := range w.Suppliers() {
		snap, err := w.Navigate(ctx, s.URL)
		if err != nil {
			t.Fatalf("Navigate(%s): %v", s.URL, err)
		}
		if snap.Supplier != s.ID || snap.URL != "http://local/supplier/"+s.ID ||
			snap.Title != "Shop "+s.Name || len(snap.Products) != 5 {
			t.Fatalf("snapshot for %s = %+v", s.ID, snap)
		}
		if snap.AtCheckout {
			t.Fatalf("listing page %s must not be at checkout", s.URL)
		}
		current, err := w.Snapshot(ctx)
		if err != nil || !reflect.DeepEqual(current, snap) {
			t.Fatalf("Snapshot after Navigate differs: %v\n%+v\n%+v", err, snap, current)
		}
		if !strings.Contains(snap.Text, "<h3>") {
			t.Fatalf("snapshot text does not render products: %s", snap.Text)
		}
	}
	cartPage, err := w.Navigate(ctx, "http://local/supplier/freshmart/cart/freshmart")
	if err != nil || !cartPage.AtCheckout {
		t.Fatalf("cart page at checkout = %v %+v", err, cartPage)
	}
	if _, err := w.Navigate(ctx, "http://local/supplier/unknown"); err == nil {
		t.Fatal("unknown supplier URL must error")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := w.Navigate(cancelled, "http://local/supplier/freshmart"); err == nil {
		t.Fatal("cancelled context must abort navigation")
	}
	if _, err := w.Snapshot(cancelled); err == nil {
		t.Fatal("cancelled context must abort snapshot")
	}
}

func TestSimulatedSearch(t *testing.T) {
	ctx := context.Background()
	w, _ := NewSimulated("")
	defer w.Close()
	cases := []struct {
		query   string
		wantIDs []string
		wantErr bool
	}{
		{"oat", []string{"fm-oat", "gb-oat", "pd-oat"}, false},
		{"OAT", []string{"fm-oat", "gb-oat", "pd-oat"}, false},
		{" eggs ", []string{"fm-eggs", "gb-eggs", "pd-eggs"}, false},
		{"breakfast", []string{"fm-eggs", "gb-eggs", "pd-eggs"}, false}, // tag-only matches
		{"", []string{"fm-oat", "fm-eggs", "fm-coffee", "fm-bread", "fm-bananas",
			"gb-oat", "gb-eggs", "gb-coffee", "gb-bananas", "gb-bread",
			"pd-oat", "pd-eggs", "pd-bread", "pd-bananas", "pd-coffee"}, false},
		{"   ", []string{"fm-oat", "fm-eggs", "fm-coffee", "fm-bread", "fm-bananas",
			"gb-oat", "gb-eggs", "gb-coffee", "gb-bananas", "gb-bread",
			"pd-oat", "pd-eggs", "pd-bread", "pd-bananas", "pd-coffee"}, false},
		{"nothing-matches-this", nil, true},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			snap, err := w.Search(ctx, c.query)
			if c.wantErr {
				if err == nil {
					t.Fatalf("Search(%q) should fail", c.query)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, p := range snap.Products {
				got = append(got, p.ID)
			}
			if !reflect.DeepEqual(got, c.wantIDs) {
				t.Fatalf("Search(%q) = %v, want %v", c.query, got, c.wantIDs)
			}
			if snap.Supplier != "search" {
				t.Fatalf("search supplier = %q", snap.Supplier)
			}
		})
	}
}

func TestSimulatedCartAndPackageSizes(t *testing.T) {
	ctx := context.Background()
	w, _ := NewSimulated("")
	defer w.Close()

	first, err := w.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	if first.Cart.Supplier != "freshmart" || first.Cart.Total.Cents != 498 || len(first.Cart.Lines) != 1 {
		t.Fatalf("cart after first add = %+v", first.Cart)
	}
	if first.Cart.Lines[0].Qty != 2 || first.Cart.Lines[0].Unit.Cents != 249 || first.Cart.Lines[0].Name != "Oat Milk 1L" {
		t.Fatalf("cart line = %+v", first.Cart.Lines[0])
	}
	second, err := w.AddToCart(ctx, "fm-oat", 3)
	if err != nil {
		t.Fatal(err)
	}
	if second.Cart.Total.Cents != 1245 || len(second.Cart.Lines) != 1 || second.Cart.Lines[0].Qty != 5 {
		t.Fatalf("cart after repeat add = %+v", second.Cart)
	}

	other, err := w.AddToCart(ctx, "gb-oat", 1)
	if err != nil || other.Cart.Supplier != "greenbox" || other.Cart.Total.Cents != 229 {
		t.Fatalf("second supplier cart = %+v %v", other.Cart, err)
	}
	fresh, err := w.Navigate(ctx, "http://local/supplier/freshmart")
	if err != nil || fresh.Cart.Total.Cents != 1245 || fresh.Cart.Supplier != "freshmart" {
		t.Fatalf("cart not isolated per supplier: %+v %v", fresh.Cart, err)
	}
	_, err = w.Navigate(ctx, "http://local/supplier/greenbox")
	if err != nil {
		t.Fatal(err)
	}
	green, err := w.Snapshot(ctx)
	if err != nil || green.Cart.Total.Cents != 229 || green.Cart.Supplier != "greenbox" {
		t.Fatalf("greenbox cart = %+v %v", green.Cart, err)
	}

	for _, c := range []struct {
		name    string
		id      string
		qty     int
		wantErr string
	}{
		{"unknown product", "nope", 1, "unknown product"},
		{"out of stock", "fm-bananas", 1, "out of stock"},
		{"zero quantity", "fm-oat", 0, "quantity"},
		{"negative quantity", "fm-oat", -1, "quantity"},
		{"quantity over 20", "fm-oat", 21, "quantity"},
		{"quantity 20 accepted", "fm-oat", 20, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w2, _ := NewSimulated("")
			defer w2.Close()
			snap, err := w2.AddToCart(ctx, c.id, c.qty)
			if c.wantErr == "" {
				if err != nil || snap.Cart.Lines[0].Qty != c.qty {
					t.Fatalf("add = %+v %v", snap, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("add error = %v, want %q", err, c.wantErr)
			}
		})
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := w.AddToCart(cancelled, "fm-oat", 1); err == nil {
		t.Fatal("cancelled context must abort cart add")
	}
}

func TestSimulatedProductMappingAndRawText(t *testing.T) {
	ctx := context.Background()
	w, _ := NewSimulated("")
	defer w.Close()
	snap, err := w.Navigate(ctx, "http://local/supplier/pantrydirect")
	if err != nil {
		t.Fatal(err)
	}
	var bread model.Product
	for _, p := range snap.Products {
		if p.ID == "pd-bread" {
			bread = p
		}
	}
	if bread.Supplier != "pantrydirect" || bread.Selector != "#product-pd-bread" ||
		bread.Price.Cents != 189 || !bread.InStock || len(bread.Tags) != 2 {
		t.Fatalf("product mapping = %+v", bread)
	}
	if !strings.Contains(bread.Raw, "4111 1111 1111 1111") {
		t.Fatal("raw hostile text lost from the snapshot")
	}
	if !strings.Contains(snap.Text, bread.Raw) || !strings.Contains(snap.Text, "Rye Loaf") {
		t.Fatalf("snapshot text lost raw product data: %s", snap.Text)
	}
}
