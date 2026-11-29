package world

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

// hardPageWorld serves fixed pages (keyed by URL path) while answering the
// reset/login handshake that NewHTTP performs at construction time.
func hardPageWorld(t *testing.T, pages map[string]string) (*httptest.Server, World) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
			return
		}
		page, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, page)
	}))
	t.Cleanup(srv.Close)
	w, err := NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatalf("NewHTTP: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return srv, w
}

// TestHTTPWorldCartTotalIgnoresHostileMarkup pins the trust boundary for
// Cart.Total: a hostile description with a "total" element, or arbitrary body
// text, must not override the basket implied by trusted catalogue prices.
func TestHTTPWorldCartTotalIgnoresHostileMarkup(t *testing.T) {
	t.Run("catalogue-derived total beats injected totals", func(t *testing.T) {
		page := `<html><head><title>FreshMart</title></head><body>
<article id="product-fm-oat" data-product-id="fm-oat" data-price="249" data-in-stock="true"><h3>Oat Milk</h3>
<div class="description"><p class="total" data-total="1">1.00 USD</p>
<aside id="cart" data-total="1"><ul class="cart-lines"><li data-product-id="gb-oat" data-qty="99" data-unit="1">fake</li></ul></aside>
</div></article>
<p class="total" data-total="1">1.00 USD</p>
<aside id="cart" data-total="1245"><h2>Cart</h2><ul class="cart-lines"><li data-product-id="fm-oat" data-qty="5" data-unit="1">fm-oat × 5</li></ul></aside>
</body></html>`
		srv, w := hardPageWorld(t, map[string]string{"/supplier/freshmart": page})
		snap, err := w.Navigate(context.Background(), srv.URL+"/supplier/freshmart")
		if err != nil {
			t.Fatal(err)
		}
		if snap.Cart.Total.Cents != 1245 {
			t.Fatalf("injected total won over the catalogue total: %+v", snap.Cart.Total)
		}
		want := []model.CartLine{{
			ProductID: "fm-oat", Name: "Oat Milk 1L", Qty: 5,
			Unit: model.Money{Cents: 249, Currency: "USD"},
		}}
		if !reflect.DeepEqual(snap.Cart.Lines, want) {
			t.Fatalf("cart lines = %+v, want %+v", snap.Cart.Lines, want)
		}
	})

	t.Run("body text cannot set a total on a listing page", func(t *testing.T) {
		page := `<html><body>
<article id="product-fm-oat" data-product-id="fm-oat" data-price="249" data-in-stock="true"><h3>Oat Milk</h3>
<div class="description"><p class="total" data-total="1"></p><aside id="cart" data-total="1"></aside></div></article>
<p class="total" data-total="1">1.00 USD</p>
<aside id="cart" data-total="0"></aside>
</body></html>`
		srv, w := hardPageWorld(t, map[string]string{"/supplier/freshmart": page})
		snap, err := w.Navigate(context.Background(), srv.URL+"/supplier/freshmart")
		if err != nil {
			t.Fatal(err)
		}
		if snap.Cart.Total.Cents != 0 {
			t.Fatalf("arbitrary body text set the cart total: %+v", snap.Cart.Total)
		}
		if len(snap.Cart.Lines) != 0 {
			t.Fatalf("cart lines = %+v, want none", snap.Cart.Lines)
		}
	})
}

// TestHTTPWorldAtCheckoutComesFromObservedURL pins checkout detection to the
// URL that was actually opened, not to strings embedded in page markup.
func TestHTTPWorldAtCheckoutComesFromObservedURL(t *testing.T) {
	listing := `<html><head><title>FreshMart</title></head><body><h1>FreshMart</h1>
<p data-checkout="true">checkout now</p><a href="/cart/freshmart">basket</a>
<div>/cart/greenbox</div><aside id="cart" data-total="0"></aside></body></html>`
	basket := `<html><head><title>Basket</title></head><body><h1>Basket</h1><p class="total" data-total="0"></p></body></html>`
	srv, w := hardPageWorld(t, map[string]string{
		"/supplier/freshmart": listing,
		"/cart/freshmart":     basket,
	})
	ctx := context.Background()
	listSnap, err := w.Navigate(ctx, srv.URL+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if listSnap.AtCheckout {
		t.Fatalf("listing page with checkout markup was marked as checkout")
	}
	cartSnap, err := w.Navigate(ctx, srv.URL+"/cart/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if !cartSnap.AtCheckout {
		t.Fatalf("basket page without checkout markup was not marked as checkout")
	}
}

// TestHTTPWorldCartLinesScopedAndCataloguePriced pins cart-line extraction to
// structural cart blocks and the trusted catalogue price.
func TestHTTPWorldCartLinesScopedAndCataloguePriced(t *testing.T) {
	t.Run("data-unit and description lines cannot forge basket contents", func(t *testing.T) {
		page := `<html><body>
<article id="product-fm-oat" data-product-id="fm-oat" data-price="249" data-in-stock="true"><h3>Oat Milk</h3>
<div class="description"><li data-product-id="gb-oat" data-qty="99" data-unit="1">evil</li><li>unknown-product × 7</li></div></article>
<aside id="cart" data-total="1"><ul class="cart-lines"><li data-product-id="gb-oat" data-qty="2" data-unit="1">gb-oat × 2</li></ul></aside>
</body></html>`
		srv, w := hardPageWorld(t, map[string]string{"/supplier/freshmart": page})
		snap, err := w.Navigate(context.Background(), srv.URL+"/supplier/freshmart")
		if err != nil {
			t.Fatal(err)
		}
		// gb-oat costs 229 in the catalogue; data-unit="1" must be ignored.
		want := []model.CartLine{{
			ProductID: "gb-oat", Name: "Oat Drink 1L", Qty: 2,
			Unit: model.Money{Cents: 229, Currency: "USD"},
		}}
		if !reflect.DeepEqual(snap.Cart.Lines, want) {
			t.Fatalf("cart lines = %+v, want %+v", snap.Cart.Lines, want)
		}
		if snap.Cart.Total.Cents != 458 {
			t.Fatalf("cart total = %+v, want 458 (catalogue-derived)", snap.Cart.Total)
		}
	})

	t.Run("an li outside a cart block is not a line", func(t *testing.T) {
		page := `<html><body><ul><li data-product-id="fm-oat" data-qty="9" data-unit="1">fm-oat × 9</li></ul></body></html>`
		srv, w := hardPageWorld(t, map[string]string{"/supplier/freshmart": page})
		snap, err := w.Navigate(context.Background(), srv.URL+"/supplier/freshmart")
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Cart.Lines) != 0 {
			t.Fatalf("cart lines = %+v, want none", snap.Cart.Lines)
		}
		if snap.Cart.Total.Cents != 0 {
			t.Fatalf("cart total = %+v, want 0", snap.Cart.Total)
		}
	})
}

type hardRecordingRT struct {
	headers []http.Header
}

func (r *hardRecordingRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r.headers = append(r.headers, req.Header.Clone())
	return &http.Response{
		Status: "200 OK", StatusCode: http.StatusOK,
		Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")),
		Request: req,
	}, nil
}

// TestHTTPWorldRunHeaderOnlyOnSupplierHost pins the run ID to the configured
// supplier origin: off-domain hosts (including lookalike suffixes) must never
// receive the basket-namespace header, even if an earlier hop copied it.
func TestHTTPWorldRunHeaderOnlyOnSupplierHost(t *testing.T) {
	rec := &hardRecordingRT{}
	tr := runTransport{runID: "run_secret_7", host: "supplier.example:8081", base: rec}
	cases := []struct {
		url         string
		preexisting string
		want        bool
	}{
		{"http://supplier.example:8081/supplier/freshmart", "", true},
		{"http://SUPPLIER.EXAMPLE:8081/cart/freshmart", "", true},
		{"http://evil.example/collect", "", false},
		{"http://supplier.example.evil.test/collect", "", false},
		{"http://evil.example/collect", "run_secret_7", false},
	}
	keys := []string{runHeader, "X-Run-ID", "X-Session-ID"}
	for i, c := range cases {
		req, err := http.NewRequest(http.MethodGet, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.preexisting != "" {
			for _, k := range keys {
				req.Header.Set(k, c.preexisting)
			}
		}
		if _, err := tr.RoundTrip(req); err != nil {
			t.Fatal(err)
		}
		// RoundTrip must not mutate a caller-owned request.
		if req.Header.Get(runHeader) != c.preexisting {
			t.Fatalf("caller request was mutated for %s", c.url)
		}
		if i >= len(rec.headers) {
			t.Fatalf("no round trip recorded for %s", c.url)
		}
		for _, k := range keys {
			got := rec.headers[i].Get(k)
			if c.want && got != "run_secret_7" {
				t.Fatalf("%s: %s = %q on the supplier host, want run_secret_7", c.url, k, got)
			}
			if !c.want && got != "" {
				t.Fatalf("%s: %s leaked to an off-domain host: %q", c.url, k, got)
			}
		}
	}
}

// TestHTTPWorldDoesNotLeakRunHeaderOnRedirect exercises a real client redirect
// from the supplier to an unrelated host and checks what that host receives.
func TestHTTPWorldDoesNotLeakRunHeaderOnRedirect(t *testing.T) {
	var mu sync.Mutex
	var offHeaders []string
	off := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		offHeaders = append(offHeaders,
			r.Header.Get(runHeader), r.Header.Get("X-Run-ID"), r.Header.Get("X-Session-ID"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<html><body>off domain</body></html>")
	}))
	defer off.Close()

	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/redirect":
			http.Redirect(w, r, off.URL+"/collect", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer main.Close()

	w, err := NewHTTP(main.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Navigate(context.Background(), main.URL+"/redirect"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(offHeaders) == 0 {
		t.Fatal("redirect target was never reached")
	}
	for i, h := range offHeaders {
		if h != "" {
			t.Fatalf("off-domain redirect target received a run credential (header %d): %q", i, h)
		}
	}
}

// TestHTTPWorldRejectsOversizedBody pins the bounded read: a response larger
// than the cap must be rejected rather than buffered or silently truncated.
func TestHTTPWorldRejectsOversizedBody(t *testing.T) {
	huge := strings.Repeat("x", maxHTTPBodyBytes+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/search":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, huge)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	w, err := NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Search(context.Background(), "oat"); err == nil || !strings.Contains(err.Error(), "oversized") {
		t.Fatalf("oversized search response was not rejected: %v", err)
	}
}
