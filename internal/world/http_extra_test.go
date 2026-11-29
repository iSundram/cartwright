package world

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

// runAwareSupplier is a small HTTP supplier that namespaces baskets by the
// same run header HTTPWorld sends. It renders both the machine-readable cart
// lines and the legacy "id × qty" text.
type runAwareSupplier struct {
	mu      sync.Mutex
	carts   map[string]map[string]int
	headers map[string][]string
	page    string // optional override for /supplier/freshmart
}

func newRunAwareSupplier() *runAwareSupplier {
	return &runAwareSupplier{
		carts:   map[string]map[string]int{},
		headers: map[string][]string{},
	}
}

func (f *runAwareSupplier) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		run := r.Header.Get(runHeader)
		f.headers[r.URL.Path] = append(f.headers[r.URL.Path], run)
		path := strings.Trim(r.URL.Path, "/")
		switch {
		case path == "reset":
			f.carts[run] = map[string]int{}
			w.WriteHeader(http.StatusOK)
		case path == "login":
			_, _ = fmt.Fprintln(w, "login ok")
		case path == "search":
			_, _ = w.Write([]byte(`<html><body><h1>Search</h1><aside id="cart" data-total="0"></aside></body></html>`))
		case path == "add":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			qty, err := strconv.Atoi(r.Form.Get("qty"))
			if err != nil {
				http.Error(w, "bad qty", http.StatusBadRequest)
				return
			}
			if f.carts[run] == nil {
				f.carts[run] = map[string]int{}
			}
			f.carts[run][r.Form.Get("id")] += qty
			w.Header().Set("X-Cart-Updated", "freshmart")
			http.Redirect(w, r, "/cart/freshmart", http.StatusSeeOther)
		case strings.HasPrefix(path, "supplier/"):
			if f.page != "" {
				_, _ = w.Write([]byte(f.page))
				return
			}
			_, _ = w.Write([]byte(f.listing(run)))
		case strings.HasPrefix(path, "cart/"):
			_, _ = w.Write([]byte(f.basket(run)))
		default:
			http.NotFound(w, r)
		}
	})
}

func (f *runAwareSupplier) totals(run string) (map[string]int, int64) {
	lines := map[string]int{}
	for id, q := range f.carts[run] {
		lines[id] = q
	}
	return lines, 0 // totals are rendered per-line below; not needed by the client
}

func cartLinesHTML(run string, lines map[string]int) string {
	var b strings.Builder
	for _, id := range []string{"fm-oat", "gb-oat"} {
		if q := lines[id]; q > 0 {
			fmt.Fprintf(&b, `<li data-product-id="%s" data-qty="%d" data-unit="249">%s × %d</li>`, id, q, id, q)
		}
	}
	return b.String()
}

func (f *runAwareSupplier) listing(run string) string {
	lines, _ := f.totals(run)
	var total int64
	for id, q := range lines {
		if id == "fm-oat" || id == "gb-oat" {
			total += 249 * int64(q)
		}
	}
	return fmt.Sprintf(`<html><head><title>FreshMart</title></head><body>
<article id="product-fm-oat" data-product-id="fm-oat" data-price="249" data-in-stock="true"><h3>Oat Milk 1L</h3></article>
<aside id="cart" data-total="%d"><h2>Cart</h2><ul class="cart-lines">%s</ul></aside>
</body></html>`, total, cartLinesHTML(run, lines))
}

func (f *runAwareSupplier) basket(run string) string {
	lines, _ := f.totals(run)
	var total int64
	for id, q := range lines {
		if id == "fm-oat" || id == "gb-oat" {
			total += 249 * int64(q)
		}
	}
	return fmt.Sprintf(`<html><head><title>Basket</title></head><body><h1>Basket</h1>
<ul class="cart-lines">%s</ul><p class="total" data-total="%d">%d.%02d USD</p></body></html>`,
		cartLinesHTML(run, lines), total, total/100, total%100)
}

func newRunAwareWorld(t *testing.T, srv *httptest.Server) World {
	t.Helper()
	w, err := NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatalf("NewHTTP: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func TestHTTPWorldCartLinesMatchSimulator(t *testing.T) {
	fake := newRunAwareSupplier()
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	w := newRunAwareWorld(t, srv)
	ctx := context.Background()

	listing, err := w.Navigate(ctx, srv.URL+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Cart.Lines) != 0 {
		t.Fatalf("empty basket should have no lines: %+v", listing.Cart.Lines)
	}
	added, err := w.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.CartLine{{
		ProductID: "fm-oat", Name: "Oat Milk 1L", Qty: 2,
		Unit: model.Money{Cents: 249, Currency: "USD"},
	}}
	if !reflect.DeepEqual(added.Cart.Lines, want) {
		t.Fatalf("cart lines = %+v, want %+v", added.Cart.Lines, want)
	}
	if added.Cart.Total.Cents != 498 {
		t.Fatalf("cart total = %+v", added.Cart.Total)
	}

	sim, err := NewSimulated("")
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	simSnap, err := sim.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(added.Cart.Lines, simSnap.Cart.Lines) {
		t.Fatalf("HTTP lines %+v differ from simulator %+v", added.Cart.Lines, simSnap.Cart.Lines)
	}
	if added.Cart.Total != simSnap.Cart.Total {
		t.Fatalf("HTTP total %+v differs from simulator %+v", added.Cart.Total, simSnap.Cart.Total)
	}

	cart, err := w.Navigate(ctx, srv.URL+"/cart/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if !cart.AtCheckout || !reflect.DeepEqual(cart.Cart.Lines, want) {
		t.Fatalf("basket snapshot = %+v", cart)
	}
}

func TestHTTPWorldParsesLegacyLinesAndIgnoresHostileLI(t *testing.T) {
	fake := newRunAwareSupplier()
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	fake.page = `<html><head><title>FreshMart</title></head><body>
<article id="x" data-product-id="fm-oat" data-price="249" data-in-stock="true"><h3>Oat Milk</h3>
<div class="description"><li>evil-product × 99</li></div></article>
<aside id="cart" data-total="747"><h2>Cart</h2><ul><li>fm-oat × 3</li></ul></aside>
</body></html>`
	w := newRunAwareWorld(t, srv)
	snap, err := w.Navigate(context.Background(), srv.URL+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.CartLine{{
		ProductID: "fm-oat", Name: "Oat Milk 1L", Qty: 3,
		Unit: model.Money{Cents: 249, Currency: "USD"},
	}}
	if !reflect.DeepEqual(snap.Cart.Lines, want) {
		t.Fatalf("legacy cart lines = %+v, want %+v", snap.Cart.Lines, want)
	}
	if snap.Cart.Total.Cents != 747 {
		t.Fatalf("cart total = %+v", snap.Cart.Total)
	}
}

func TestHTTPWorldRunHeaderOnEveryRequest(t *testing.T) {
	fake := newRunAwareSupplier()
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()

	w1 := newRunAwareWorld(t, srv)
	w2 := newRunAwareWorld(t, srv)
	ctx := context.Background()
	if _, err := w1.Navigate(ctx, srv.URL+"/supplier/freshmart"); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.Navigate(ctx, srv.URL+"/supplier/freshmart"); err != nil {
		t.Fatal(err)
	}
	if _, err := w1.AddToCart(ctx, "fm-oat", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := w2.AddToCart(ctx, "gb-oat", 1); err != nil {
		t.Fatal(err)
	}

	ids := map[string]bool{}
	for path, seen := range fake.headers {
		if len(seen) == 0 {
			t.Fatalf("no run header on %s", path)
		}
		for _, id := range seen {
			if !strings.HasPrefix(id, "run_") {
				t.Fatalf("run header %q on %s is not a run ID", id, path)
			}
			ids[id] = true
		}
	}
	if len(ids) != 2 {
		t.Fatalf("expected two distinct run IDs, got %v", ids)
	}

	// The same ID is used throughout one world, including the initial reset
	// and login performed by NewHTTP.
	resetSeen := fake.headers["/reset"]
	if len(resetSeen) < 2 || !ids[resetSeen[0]] || !ids[resetSeen[1]] {
		t.Fatalf("reset requests did not carry run IDs: %v", resetSeen)
	}
}

func TestHTTPWorldHonoursRunIDEnvironment(t *testing.T) {
	fake := newRunAwareSupplier()
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()

	t.Setenv("CARTWRIGHT_RUN_ID", "resume-42")
	w := newRunAwareWorld(t, srv)
	if _, err := w.Search(context.Background(), "oat"); err != nil {
		t.Fatal(err)
	}
	for path, seen := range fake.headers {
		for _, id := range seen {
			if id != "resume-42" {
				t.Fatalf("%s carried run %q, want resume-42", path, id)
			}
		}
	}
}

func TestConcurrentHTTPWorldsDoNotContaminate(t *testing.T) {
	fake := newRunAwareSupplier()
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()

	const runs = 6
	errs := make(chan error, runs)
	var wg sync.WaitGroup
	for i := 0; i < runs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w, err := NewHTTP(srv.URL, "")
			if err != nil {
				errs <- err
				return
			}
			defer w.Close()
			qty := i + 1
			snap, err := w.AddToCart(context.Background(), "fm-oat", qty)
			if err != nil {
				errs <- err
				return
			}
			want := int64(249 * qty)
			if snap.Cart.Total.Cents != want || len(snap.Cart.Lines) != 1 || snap.Cart.Lines[0].Qty != qty {
				errs <- fmt.Errorf("run %d: contaminated cart %+v (want %d cents, qty %d)", i, snap.Cart, want, qty)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}
