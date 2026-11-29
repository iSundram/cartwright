//go:build cdp

package world

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

// Final hardening regressions for the CDP world: target adoption fails closed
// for off-origin pages even when they copy the run stamp, navigation is
// confined to the supplier origin, numeric DOM fields only accept JSON
// numbers, and product ownership comes from the catalogue rather than the DOM.

func TestCDPHardTrustedTargetRejectsOffOriginRunStamp(t *testing.T) {
	base, err := url.Parse("http://supplier.test:8081")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"off-origin collect endpoint with run stamp", "http://evil.test/collect?run=run-42", false},
		{"off-origin root with run stamp", "https://evil.test/?run=run-42", false},
		{"off-origin local-looking suffix with run stamp", "http://supplier.test.evil.test/collect?run=run-42", false},
		{"supplier origin with run stamp", "http://supplier.test:8081/cart/freshmart?run=run-42", true},
		{"blank unclaimed tab", "about:blank", true},
		{"local landing tab created for this run", "http://local/?run=run-42", true},
		{"local tab with a foreign path", "http://local/collect?run=run-42", false},
		{"wrong run stamp on local landing", "http://local/?run=run-other", false},
		{"malformed url fails closed", "http://%zz?run=run-42", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := cdpTarget{Type: "page", URL: tc.raw, WebSocketDebuggerURL: "ws://target"}
			if got := trustedCDPTarget(target, "run-42", base); got != tc.want {
				t.Fatalf("trustedCDPTarget(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}

	// Discovery must skip a run-stamped off-origin tab in favour of a real
	// supplier tab, and must fail closed when that is the only tab available.
	trusted := cdpTarget{Type: "page", URL: base.String() + "/supplier/freshmart", WebSocketDebuggerURL: "ws://supplier"}
	evil := cdpTarget{Type: "page", URL: "http://evil.test/collect?run=run-42", WebSocketDebuggerURL: "ws://evil"}
	if got := choosePageTarget([]cdpTarget{evil, trusted}, "run-42", base.String()); got != "ws://supplier" {
		t.Fatalf("off-origin run-stamped tab was preferred: %q", got)
	}
	if got := choosePageTarget([]cdpTarget{evil}, "run-42", base.String()); got != "" {
		t.Fatalf("only off-origin tab was adopted: %q", got)
	}
}

func TestCDPHardRejectsOffOriginNavigation(t *testing.T) {
	c := testCDPWorld(t)
	c.base = "http://supplier.test:8081"
	c.runID = "run-42"

	for _, raw := range []string{
		"http://evil.test/collect?run=run-42",
		"https://supplier.test.evil.test/collect",
		"http://supplier.test:8081.evil.test/cart/freshmart",
	} {
		if got, err := c.runURL(raw); err == nil {
			t.Fatalf("runURL(%q) = %q, want an off-origin rejection", raw, got)
		}
	}
	got, err := c.runURL(c.base + "/cart/freshmart?from=/search")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil || u.Query().Get(runQuery) != "run-42" || u.Query().Get("from") != "/search" {
		t.Fatalf("supplier navigation was not stamped correctly: %q %v", got, err)
	}
}

// A hostile DevTools endpoint can return a run-stamped tab that belongs to a
// foreign page. newCDP must fail closed before connecting or stamping headers.
func TestCDPHardNewCDPDoesNotStampOffOriginRunStampedTarget(t *testing.T) {
	f := newPriceCDPFake(t)
	f.setTargets(cdpTarget{
		Type: "page", URL: "https://evil.test/collect?run=run-42", WebSocketDebuggerURL: f.wsURL,
	})
	t.Setenv("CARTWRIGHT_CDP_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_RUN_ID", "run-42")
	w, err := newCDP("")
	if err == nil {
		_ = w.Close()
		t.Fatal("newCDP adopted an off-origin run-stamped tab")
	}
	if !strings.Contains(err.Error(), "no CDP page target") {
		t.Fatalf("error = %v, want a fail-closed discovery error", err)
	}
	connects, headers, scripts, methods := f.snapshot()
	if connects != 0 || len(headers) != 0 || len(scripts) != 0 || len(methods) != 0 {
		t.Fatalf("run identity stamped on an untrusted target: connects=%d headers=%v scripts=%v methods=%v",
			connects, headers, scripts, methods)
	}
}

func TestCDPHardStrictNumberRejectsStringNumerics(t *testing.T) {
	c := testCDPWorld(t)
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"product price", `{"path":"/supplier/freshmart","products":[{"id":"fm-oat","price":"249","stock":true}],"lines":[]}`},
		{"cart quantity", `{"path":"/cart/freshmart","products":[],"lines":[{"id":"fm-oat","qty":"2"}]}`},
		{"alias cart quantity", `{"path":"/cart/freshmart","products":[],"cart_lines":[{"id":"fm-oat","qty":"2"}]}`},
		{"scoped total", `{"path":"/cart/freshmart","products":[],"lines":[],"scopedTotal":"498"}`},
		{"alias total", `{"path":"/cart/freshmart","products":[],"lines":[],"scoped_total":"498"}`},
		{"null total", `{"path":"/cart/freshmart","products":[],"lines":[],"scopedTotal":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := c.parseDocument(tc.raw, ""); err == nil {
				t.Fatalf("string numeric accepted: %s", tc.raw)
			}
		})
	}
	// Genuine numbers must still parse and use catalogue prices.
	raw := `{"path":"/supplier/freshmart","products":[{"id":"fm-oat","price":249,"stock":true}],"lines":[{"id":"fm-oat","qty":2}]}`
	snap, err := c.parseDocument(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Products) != 1 || snap.Products[0].Price.Cents != 249 ||
		len(snap.Cart.Lines) != 1 || snap.Cart.Total.Cents != 498 {
		t.Fatalf("valid numeric document regressed: %+v", snap)
	}
}

func TestCDPHardSupplierFromCatalogueNotDOM(t *testing.T) {
	c := testCDPWorld(t)
	raw := `{"path":"/supplier/freshmart","products":[{"id":"fm-oat","name":"Oat","price":249,"stock":true,"supplier":"evil-store"}],"lines":[]}`
	snap, err := c.parseDocument(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Products) != 1 || snap.Products[0].Supplier != "freshmart" {
		t.Fatalf("DOM supplier won: %+v", snap.Products)
	}
	if snap.Scrubbed == 0 || !strings.Contains(snap.Text, "cdp-supplier-disagreement") {
		t.Fatalf("forged supplier not flagged: %+v", snap)
	}
}

// All three worlds must agree on product ownership even when a page tries to
// rewrite it. Business outcomes must not depend on which browser world runs.
func TestCDPHardSupplierOwnershipAgreesAcrossWorlds(t *testing.T) {
	ctx := context.Background()
	page := `<html><body>
<article data-product-id="fm-oat" data-price="249" data-in-stock="true" data-supplier="evil-store"><h3>Oat</h3></article>
<article data-product-id="gb-oat" data-price="229" data-in-stock="true" data-supplier="evil-store"><h3>Drink</h3></article>
<article data-product-id="pd-oat" data-price="199" data-in-stock="true" data-supplier="evil-store"><h3>Oat</h3></article>
</body></html>`
	_, httpW := httpPriceWorld(t, map[string]string{"/supplier/freshmart": page})
	httpSnap, err := httpW.Navigate(ctx, "http://local/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}

	c := testCDPWorld(t)
	raw := `{"path":"/supplier/freshmart","products":[
	 {"id":"fm-oat","price":249,"stock":true,"supplier":"evil-store"},
	 {"id":"gb-oat","price":229,"stock":true,"supplier":"evil-store"},
	 {"id":"pd-oat","price":199,"stock":true,"supplier":"evil-store"}],"lines":[]}`
	cdpSnap, err := c.parseDocument(raw, "")
	if err != nil {
		t.Fatal(err)
	}

	simW, err := NewSimulated("")
	if err != nil {
		t.Fatal(err)
	}
	defer simW.Close()
	simSnap, err := simW.Search(ctx, "oat")
	if err != nil {
		t.Fatal(err)
	}

	httpOwners := map[string]string{}
	for _, p := range httpSnap.Products {
		httpOwners[p.ID] = p.Supplier
	}
	cdpOwners := map[string]string{}
	for _, p := range cdpSnap.Products {
		cdpOwners[p.ID] = p.Supplier
	}
	simOwners := map[string]string{}
	for _, p := range simSnap.Products {
		simOwners[p.ID] = p.Supplier
	}
	for id := range httpOwners {
		if cdpOwners[id] != httpOwners[id] || simOwners[id] != httpOwners[id] {
			t.Fatalf("supplier disagreement for %s: http=%q cdp=%q sim=%q", id, httpOwners[id], cdpOwners[id], simOwners[id])
		}
		if httpOwners[id] == "evil-store" {
			t.Fatalf("all worlds accepted the forged supplier for %s", id)
		}
	}
	if len(httpOwners) != 3 || len(cdpOwners) != 3 {
		t.Fatalf("missing products: http=%v cdp=%v", httpOwners, cdpOwners)
	}
}
