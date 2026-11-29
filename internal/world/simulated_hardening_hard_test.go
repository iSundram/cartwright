package world

import (
	"context"
	"testing"
)

// Final hardening regressions for the simulator: checkout is derived from a
// recognised path prefix (never from a substring/query/fragment), and product
// ownership comes from the trusted catalogue just as in HTTP and CDP.

func TestSimulatedHardAtCheckoutUsesPathPrefix(t *testing.T) {
	for _, tc := range []struct {
		rawURL   string
		checkout bool
	}{
		{"http://local/cart/freshmart", true},
		{"http://local/cart/freshmart?from=/supplier/freshmart", true},
		{"http://local/supplier/freshmart/cart/freshmart", true},
		{"http://local/supplier/freshmart", false},
		{"http://local/supplier/freshmart?next=/cart/evil", false},
		{"http://local/supplier/freshmart#/cart/evil", false},
		{"http://local/products/cart/evil", false},
		{"http://local/supplier/cart/freshmart", false},
		{"http://local/search?q=/cart/freshmart", false},
		{"http://%zz/cart/freshmart", false},
	} {
		if got := atCheckoutPath(tc.rawURL); got != tc.checkout {
			t.Errorf("atCheckoutPath(%q) = %v, want %v", tc.rawURL, got, tc.checkout)
		}
	}
}

// The simulator and the HTTP world must agree on the canonical routes the
// engine actually navigates to, so stop-at-checkout fires in both worlds.
func TestSimulatedHardCheckoutAgreesWithHTTPOnCanonicalRoutes(t *testing.T) {
	for _, path := range []string{"/cart/freshmart", "/supplier/freshmart", "/search"} {
		u := "http://local" + path
		if sim, httpWorld := atCheckoutPath(u), isCartPath(u); sim != httpWorld {
			t.Errorf("path %q: sim AtCheckout=%v, HTTP AtCheckout=%v", path, sim, httpWorld)
		}
	}
}

func TestSimulatedHardProductSupplierFromCatalogue(t *testing.T) {
	ctx := context.Background()
	w, err := NewSimulated("")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	want := map[string]string{
		"fm-oat": "freshmart",
		"gb-oat": "greenbox",
		"pd-oat": "pantrydirect",
	}
	search, err := w.Search(ctx, "oat")
	if err != nil {
		t.Fatal(err)
	}
	if search.Supplier != "search" {
		t.Fatalf("search snapshot supplier = %q, want search", search.Supplier)
	}
	for _, p := range search.Products {
		if expected, ok := want[p.ID]; ok && p.Supplier != expected {
			t.Errorf("search product %s supplier = %q, want %q", p.ID, p.Supplier, expected)
		}
	}

	listing, err := w.Navigate(ctx, "http://local/supplier/greenbox")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range listing.Products {
		if p.Supplier != "greenbox" {
			t.Errorf("listing product %s supplier = %q, want greenbox", p.ID, p.Supplier)
		}
	}
}
