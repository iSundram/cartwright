package world

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

// These regressions pin the HTTP world's trust boundary after the final
// hardening pass: committed quantities must win over page markup, a write that
// may have committed before a 5xx must not look like a clean failure, checkout
// must follow the final redirect URL, and supplier identity/money must never
// come from the page.

func hardHTTPServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func hardHTTPWorld(t *testing.T, base string) *HTTPWorld {
	t.Helper()
	w, err := NewHTTP(base, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w.(*HTTPWorld)
}

func hasHTTPFindingKind(fs []model.Finding, kind string) bool {
	for _, f := range fs {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

// TestHTTPHardCommittedQtyBeatsPageQty pins mergeCartLines: a page that
// under-renders a quantity cannot shrink a basket this world committed, and
// the total is recomputed from the catalogue-priced merged lines.
func TestHTTPHardCommittedQtyBeatsPageQty(t *testing.T) {
	srv := hardHTTPServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/add":
			_ = r.ParseForm()
			w.Header().Set("X-Cart-Updated", "freshmart")
			w.WriteHeader(http.StatusSeeOther)
		case "/supplier/freshmart":
			// The hostile page says qty=1 and claims a 249-cent total; the
			// world committed qty=3, so the trusted total is 747.
			_, _ = fmt.Fprint(w, `<html><body>
<article data-product-id="fm-oat" data-price="249" data-in-stock="true"><h3>Oat Milk</h3></article>
<aside id="cart" data-total="249"><ul class="cart-lines">
<li data-product-id="fm-oat" data-qty="1" data-unit="1">fm-oat × 1</li>
</ul></aside></body></html>`)
		default:
			http.NotFound(w, r)
		}
	})
	w := hardHTTPWorld(t, srv.URL)
	ctx := context.Background()

	snap, err := w.AddToCart(ctx, "fm-oat", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Cart.Lines) != 1 || snap.Cart.Lines[0].Qty != 3 || snap.Cart.Lines[0].Unit.Cents != 249 {
		t.Fatalf("committed qty lost to page qty: %+v", snap.Cart.Lines)
	}
	if snap.Cart.Total.Cents != 747 {
		t.Fatalf("total = %d, want 747 from catalogue-priced committed lines", snap.Cart.Total.Cents)
	}
	if !hasHTTPDisagreement(w.PriceDisagreements(), "total", "", 249, 747) {
		t.Fatalf("forged page total not flagged: %+v", w.PriceDisagreements())
	}

	again, err := w.Navigate(ctx, srv.URL+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if again.Cart.Total.Cents != 747 || again.Cart.Lines[0].Qty != 3 {
		t.Fatalf("re-read basket regressed: %+v", again.Cart)
	}
}

// TestHTTPHardUnknownWriteDoesNotReplan pins the ambiguous-write path: the
// supplier applies the write and then answers 503. The world must treat the
// outcome as UNKNOWN, record it against that supplier's basket, and return a
// snapshot rather than a plain failure that would make the engine replan the
// same item to another supplier and spend twice.
func TestHTTPHardUnknownWriteDoesNotReplan(t *testing.T) {
	srv := hardHTTPServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/add":
			// Commit first, then answer with an error.
			w.Header().Set("X-Cart-Updated", "freshmart")
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/supplier/freshmart":
			_, _ = fmt.Fprint(w, `<html><body><article data-product-id="fm-oat" data-price="249" data-in-stock="true"><h3>Oat Milk</h3></article></body></html>`)
		default:
			http.NotFound(w, r)
		}
	})
	w := hardHTTPWorld(t, srv.URL)
	snap, err := w.AddToCart(context.Background(), "fm-oat", 2)
	if err != nil {
		t.Fatalf("ambiguous committed write surfaced as a replan-triggering error: %v", err)
	}
	if len(snap.Cart.Lines) != 1 || snap.Cart.Lines[0].Qty != 2 || snap.Cart.Total.Cents != 498 {
		t.Fatalf("ambiguous write not recorded conservatively: %+v", snap.Cart)
	}
	if !strings.Contains(snap.Text, "http-write-unknown") || snap.Scrubbed == 0 {
		t.Fatalf("ambiguous outcome not flagged on the snapshot: %+v", snap)
	}
	hw := w
	if !hasHTTPFindingKind(hw.Findings(), "write-unknown") {
		t.Fatalf("ambiguous outcome not recorded as a finding: %+v", hw.Findings())
	}
	// No other supplier's basket was touched: there is nothing to replan.
	if len(hw.basket) != 1 || hw.basket["freshmart"]["fm-oat"] != 2 {
		t.Fatalf("baskets after ambiguous write = %+v, want only freshmart/fm-oat=2", hw.basket)
	}
}

// TestHTTPHardAtCheckoutFollowsFinalRedirect pins defect 4: checkout is a
// property of the URL that actually answered the request, not the URL that
// was requested before a redirect chain.
func TestHTTPHardAtCheckoutFollowsFinalRedirect(t *testing.T) {
	srv := hardHTTPServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/start":
			http.Redirect(w, r, "/cart/freshmart", http.StatusFound)
		case "/back":
			http.Redirect(w, r, "/supplier/freshmart", http.StatusFound)
		case "/cart/freshmart":
			_, _ = fmt.Fprint(w, `<html><body><h1>Basket</h1></body></html>`)
		case "/supplier/freshmart":
			_, _ = fmt.Fprint(w, `<html><body><h1>FreshMart</h1></body></html>`)
		default:
			http.NotFound(w, r)
		}
	})
	w := hardHTTPWorld(t, srv.URL)
	ctx := context.Background()

	basket, err := w.Navigate(ctx, srv.URL+"/start")
	if err != nil {
		t.Fatal(err)
	}
	if !basket.AtCheckout || !strings.HasSuffix(basket.URL, "/cart/freshmart") {
		t.Fatalf("pre-redirect URL used for checkout: %+v", basket)
	}

	listing, err := w.Navigate(ctx, srv.URL+"/back")
	if err != nil {
		t.Fatal(err)
	}
	if listing.AtCheckout || !strings.HasSuffix(listing.URL, "/supplier/freshmart") {
		t.Fatalf("redirect away from basket kept checkout: %+v", listing)
	}
}

// TestHTTPHardSearchNeverAdoptsClaimedTotal pins defect 6. A search result
// has no basket: a claimed total is either flagged as unverified evidence or,
// when it is zero, silently ignored as the legitimate empty-cart value.
func TestHTTPHardSearchNeverAdoptsClaimedTotal(t *testing.T) {
	for _, tc := range []struct {
		name        string
		total       string
		wantFlag    bool
		wantFinding bool
	}{
		{"claimed fortune", "999999", true, true},
		{"zero is not a disagreement", "0", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := hardHTTPServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/reset", "/login":
					w.WriteHeader(http.StatusOK)
				case "/search":
					_, _ = fmt.Fprintf(w, `<html><body><h1>Search</h1><aside id="cart" data-total="%s"></aside></body></html>`, tc.total)
				default:
					http.NotFound(w, r)
				}
			})
			w := hardHTTPWorld(t, srv.URL)
			snap, err := w.Search(context.Background(), "oat")
			if err != nil {
				t.Fatal(err)
			}
			if snap.Cart.Total.Cents != 0 || len(snap.Cart.Lines) != 0 {
				t.Fatalf("search claimed total was adopted: %+v", snap.Cart)
			}
			flag := strings.Contains(snap.Text, "http-total-disagreement")
			if flag != tc.wantFlag || (snap.Scrubbed > 0) != tc.wantFlag {
				t.Fatalf("flag=%v scrubbed=%d, want flag=%v: %q", flag, snap.Scrubbed, tc.wantFlag, snap.Text)
			}
			finding := hasHTTPFindingKind(w.Findings(), "search-total-claim")
			if finding != tc.wantFinding {
				t.Fatalf("search-total-claim finding=%v, want %v", finding, tc.wantFinding)
			}
		})
	}
}

// TestHTTPHardSupplierFromCatalogueNotDOM pins defect 2 for HTTP. A forged
// data-supplier cannot change the product's owner; the mismatch is recorded.
func TestHTTPHardSupplierFromCatalogueNotDOM(t *testing.T) {
	page := `<html><body>
<article data-product-id="fm-oat" data-price="249" data-in-stock="true" data-supplier="greenbox"><h3>Oat Milk</h3></article>
</body></html>`
	_, world := httpPriceWorld(t, map[string]string{"/supplier/freshmart": page})
	snap, err := world.Navigate(context.Background(), "http://local/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Products) != 1 || snap.Products[0].Supplier != "freshmart" {
		t.Fatalf("DOM supplier won: %+v", snap.Products)
	}
	if snap.Scrubbed == 0 || !strings.Contains(snap.Text, "http-supplier-disagreement") {
		t.Fatalf("forged supplier not flagged: %+v", snap)
	}
	if !hasHTTPFindingKind(world.(*HTTPWorld).Findings(), "supplier-disagreement") {
		t.Fatalf("supplier disagreement finding missing")
	}
}

// TestHTTPHardSupplierFallbackStripsQuery pins defect 7: when no product can
// name a supplier, only the parsed URL path may supply a fallback. Query
// values such as ?q=freshmart or ?supplier=greenbox are untrusted text.
func TestHTTPHardSupplierFallbackStripsQuery(t *testing.T) {
	for _, tc := range []struct {
		name, path, page, want string
	}{
		{
			"search query must not name the supplier",
			"/search",
			`<html><body><aside id="cart" data-total="0"></aside></body></html>`,
			"",
		},
		{
			"supplier query cannot override the path",
			"/supplier/freshmart",
			`<html><body><aside id="cart" data-total="0"></aside></body></html>`,
			"freshmart",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := hardHTTPServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/reset", "/login":
					w.WriteHeader(http.StatusOK)
				default:
					_, _ = fmt.Fprint(w, tc.page)
				}
			})
			w := hardHTTPWorld(t, srv.URL)
			query := "?q=freshmart&supplier=greenbox"
			snap, err := w.Navigate(context.Background(), srv.URL+tc.path+query)
			if err != nil {
				t.Fatal(err)
			}
			if snap.Supplier != tc.want {
				t.Fatalf("Navigate(%s%s) supplier = %q, want %q", tc.path, query, snap.Supplier, tc.want)
			}
		})
	}
}
