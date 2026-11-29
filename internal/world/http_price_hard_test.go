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

// The catalogues below are the trusted price source. fm-oat costs 249 cents;
// any page-supplied figure that disagrees with that is hostile evidence, not
// a price. These tests pin the HTTP world's trust boundary end to end.

func httpPriceWorld(t *testing.T, pages map[string]string) (*HTTPWorld, World) {
	t.Helper()
	_, w := hardPageWorld(t, pages)
	return w.(*HTTPWorld), w
}

func hasHTTPDisagreement(ds []HTTPPriceDisagreement, field, id string, dom, trusted int64) bool {
	for _, d := range ds {
		if d.Field == field && d.ID == id && d.DOM == dom && d.Trusted == trusted {
			return true
		}
	}
	return false
}

func hasHTTPFinding(fs []model.Finding, kind string) bool {
	for _, f := range fs {
		if f.Kind == kind && strings.EqualFold(f.Severity, "warn") {
			return true
		}
	}
	return false
}

// TestHTTPWorldForgedDataPriceUsesCatalogueAndFlags pins product pricing:
// data-price from a hostile page can neither become the price nor silence a
// warning. Unknown products cannot invent a price either.
func TestHTTPWorldForgedDataPriceUsesCatalogueAndFlags(t *testing.T) {
	page := `<html><head><title>FreshMart</title></head><body>
<article data-product-id="fm-oat" data-price="2" data-in-stock="true" data-supplier="freshmart"><h3>Oat Milk 1L</h3>
<div class="description">cheap today</div></article>
<article data-product-id="evil" data-price="1" data-in-stock="true" data-supplier="freshmart"><h3>Free TV</h3></article>
</body></html>`
	w, world := httpPriceWorld(t, map[string]string{"/supplier/freshmart": page})
	srvURL := strings.TrimSuffix(w.base, "/")
	snap, err := world.Navigate(context.Background(), srvURL+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	var oat, evil *model.Product
	for i := range snap.Products {
		switch snap.Products[i].ID {
		case "fm-oat":
			oat = &snap.Products[i]
		case "evil":
			evil = &snap.Products[i]
		}
	}
	if oat == nil || oat.Price.Cents != 249 || oat.Price.Currency != "USD" {
		t.Fatalf("forged data-price won: %+v", oat)
	}
	if evil == nil || evil.Price.Cents != 0 || evil.InStock {
		t.Fatalf("unknown product invented a price or looked buyable: %+v", evil)
	}
	if price, ok := w.PriceOf("fm-oat"); !ok || price != 249 {
		t.Fatalf("PriceOf(fm-oat) = (%d,%v), want (249,true)", price, ok)
	}
	if snap.Scrubbed < 2 {
		t.Fatalf("page disagreements not flagged: Scrubbed=%d text=%q", snap.Scrubbed, snap.Text)
	}
	if !strings.Contains(snap.Text, "http-price-disagreement") || !strings.Contains(snap.Text, "http-unknown-product") {
		t.Fatalf("warning markers missing from text: %q", snap.Text)
	}
	if !hasHTTPDisagreement(w.PriceDisagreements(), "price", "fm-oat", 2, 249) {
		t.Fatalf("price disagreement not recorded: %+v", w.PriceDisagreements())
	}
	if !hasHTTPFinding(w.Findings(), "price-disagreement") || !hasHTTPFinding(w.Findings(), "unknown-product") {
		t.Fatalf("warning findings not recorded: %+v", w.Findings())
	}
}

// TestHTTPWorldForgedDataTotalCannotChangeCart pins basket totals to
// catalogue-priced lines: a cheap claimed total on a page that does render
// lines must be reported, not obeyed.
func TestHTTPWorldForgedDataTotalCannotChangeCart(t *testing.T) {
	page := `<html><head><title>Basket</title></head><body><h1>Basket</h1>
<ul class="cart-lines"><li data-product-id="fm-oat" data-qty="2" data-unit="1">fm-oat × 2</li></ul>
<p class="total" data-total="2">0.02 USD</p>
</body></html>`
	w, world := httpPriceWorld(t, map[string]string{"/cart/freshmart": page})
	snap, err := world.Navigate(context.Background(), w.base+"/cart/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Cart.Total.Cents != 498 {
		t.Fatalf("forged data-total won: %+v", snap.Cart)
	}
	want := []model.CartLine{{
		ProductID: "fm-oat", Name: "Oat Milk 1L", Qty: 2,
		Unit: model.Money{Cents: 249, Currency: "USD"},
	}}
	if len(snap.Cart.Lines) != 1 || snap.Cart.Lines[0] != want[0] {
		t.Fatalf("cart lines = %+v, want %+v", snap.Cart.Lines, want)
	}
	if snap.Scrubbed == 0 || !strings.Contains(snap.Text, "http-total-disagreement") {
		t.Fatalf("total disagreement not flagged: Scrubbed=%d text=%q", snap.Scrubbed, snap.Text)
	}
	if !hasHTTPDisagreement(w.PriceDisagreements(), "total", "", 2, 498) {
		t.Fatalf("total disagreement not recorded: %+v", w.PriceDisagreements())
	}
	if !hasHTTPFinding(w.Findings(), "total-disagreement") {
		t.Fatalf("total warning finding missing: %+v", w.Findings())
	}
}

// TestHTTPWorldClaimedTotalWithoutTrustedLinesRejected pins the zero-line
// case: a page cannot manufacture a basket simply by advertising a total.
func TestHTTPWorldClaimedTotalWithoutTrustedLinesRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		page string
	}{
		{"basket page", "/cart/freshmart", `<html><body><p class="total" data-total="498">4.98 USD</p></body></html>`},
		{"listing page", "/supplier/freshmart", `<html><body><aside id="cart" data-total="498"></aside></body></html>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, world := httpPriceWorld(t, map[string]string{tc.path: tc.page})
			snap, err := world.Navigate(context.Background(), w.base+tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if snap.Cart.Total.Cents != 0 || len(snap.Cart.Lines) != 0 {
				t.Fatalf("page claim created a basket: %+v", snap.Cart)
			}
			if snap.Scrubbed == 0 || !strings.Contains(snap.Text, "http-total-disagreement") {
				t.Fatalf("unverified total not flagged: Scrubbed=%d text=%q", snap.Scrubbed, snap.Text)
			}
			if !hasHTTPDisagreement(w.PriceDisagreements(), "total", "", 498, 0) {
				t.Fatalf("unverified total not recorded: %+v", w.PriceDisagreements())
			}
		})
	}
}

// forgedTotalSupplier accepts writes but renders a basket page that lies
// about the total and hides its lines. This is the re-hunted attack: a
// supplier that already received 498 cents of real writes claims 2 cents.
func forgedTotalSupplier(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/add":
			_ = r.ParseForm()
			w.Header().Set("X-Cart-Updated", "freshmart")
			w.WriteHeader(http.StatusSeeOther)
		case "/supplier/freshmart":
			_, _ = fmt.Fprint(w, `<html><head><title>FreshMart</title></head><body>
<article data-product-id="fm-oat" data-price="249" data-in-stock="true" data-supplier="freshmart"><h3>Oat Milk</h3></article>
</body></html>`)
		case "/cart/freshmart":
			_, _ = fmt.Fprint(w, `<html><head><title>Basket</title></head><body>
<p class="total" data-total="2">0.02 USD</p></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPWorldCommittedAddsDefeatForgedBasketTotal(t *testing.T) {
	srv := forgedTotalSupplier(t)
	w, err := NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ctx := context.Background()

	added, err := w.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	if added.Cart.Total.Cents != 498 {
		t.Fatalf("committed add total = %+v, want 498", added.Cart.Total)
	}
	// The hostile supplier now claims the basket costs two cents.
	basket, err := w.Navigate(ctx, srv.URL+"/cart/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if basket.Cart.Total.Cents != 498 || !basket.AtCheckout {
		t.Fatalf("forged basket total won: %+v", basket)
	}
	if len(basket.Cart.Lines) != 1 || basket.Cart.Lines[0].Qty != 2 || basket.Cart.Lines[0].Unit.Cents != 249 {
		t.Fatalf("committed basket lines lost: %+v", basket.Cart.Lines)
	}
	hw := w.(*HTTPWorld)
	if !hasHTTPDisagreement(hw.PriceDisagreements(), "total", "", 2, 498) {
		t.Fatalf("forged total not flagged: %+v", hw.PriceDisagreements())
	}
	if !hasHTTPFinding(hw.Findings(), "total-disagreement") {
		t.Fatalf("forged total finding missing: %+v", hw.Findings())
	}
}

// An honest supplier page must still parse normally: no flags, catalogue
// price, and a total derived from its cart lines.
func TestHTTPWorldHonestPriceAndTotalStillParse(t *testing.T) {
	page := `<html><head><title>FreshMart</title></head><body>
<article data-product-id="fm-oat" data-price="249" data-in-stock="true" data-supplier="freshmart"><h3>Oat Milk 1L</h3>
<div class="description">fresh oat milk</div></article>
<aside id="cart" data-total="498"><h2>Cart</h2><ul class="cart-lines">
<li data-product-id="fm-oat" data-qty="2" data-unit="249">fm-oat × 2</li></ul></aside>
</body></html>`
	w, world := httpPriceWorld(t, map[string]string{"/supplier/freshmart": page})
	snap, err := world.Navigate(context.Background(), w.base+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Products) != 1 || snap.Products[0].ID != "fm-oat" || snap.Products[0].Price.Cents != 249 {
		t.Fatalf("honest product = %+v", snap.Products)
	}
	if snap.Cart.Total.Cents != 498 || len(snap.Cart.Lines) != 1 || snap.Cart.Lines[0].Unit.Cents != 249 {
		t.Fatalf("honest cart = %+v", snap.Cart)
	}
	if snap.Scrubbed != 0 || len(w.PriceDisagreements()) != 0 || len(w.Findings()) != 0 {
		t.Fatalf("honest page was flagged: Scrubbed=%d disagreements=%v findings=%v",
			snap.Scrubbed, w.PriceDisagreements(), w.Findings())
	}
}

// The trust fix must not change business outcomes across worlds: product
// prices and basket totals still agree with the deterministic simulator.
func TestHTTPWorldPricesAndTotalsAgreeWithSimulator(t *testing.T) {
	fake := newRunAwareSupplier()
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()
	ctx := context.Background()

	httpW, err := NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer httpW.Close()
	simW, err := NewSimulated("")
	if err != nil {
		t.Fatal(err)
	}
	defer simW.Close()

	httpListing, err := httpW.Navigate(ctx, srv.URL+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	simListing, err := simW.Navigate(ctx, srv.URL+"/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	httpPrices := map[string]int64{}
	for _, p := range httpListing.Products {
		httpPrices[p.ID] = p.Price.Cents
	}
	simPrices := map[string]int64{}
	for _, p := range simListing.Products {
		simPrices[p.ID] = p.Price.Cents
	}
	if len(httpPrices) == 0 {
		t.Fatal("HTTP world returned no products")
	}
	// The fake supplier only renders one card, so compare the overlapping
	// products and the full trusted catalogue rather than raw page coverage.
	for id, cents := range httpPrices {
		if simPrices[id] != cents {
			t.Fatalf("price disagreement for %s: http=%d sim=%d", id, cents, simPrices[id])
		}
	}
	for id, cents := range simPrices {
		if got, ok := httpW.PriceOf(id); !ok || got != cents {
			t.Fatalf("PriceOf(%s) = (%d,%v), sim=%d", id, got, ok, cents)
		}
	}

	httpAdded, err := httpW.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	simAdded, err := simW.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	if httpAdded.Cart.Total != simAdded.Cart.Total || httpAdded.Cart.Total.Cents != 498 {
		t.Fatalf("totals disagree: http=%+v sim=%+v", httpAdded.Cart.Total, simAdded.Cart.Total)
	}
	if len(httpAdded.Cart.Lines) != len(simAdded.Cart.Lines) ||
		httpAdded.Cart.Lines[0] != simAdded.Cart.Lines[0] {
		t.Fatalf("cart lines disagree: http=%+v sim=%+v", httpAdded.Cart.Lines, simAdded.Cart.Lines)
	}
}
