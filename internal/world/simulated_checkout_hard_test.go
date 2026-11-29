package world

import (
	"context"
	"testing"
)

// Checkout is a property of the parsed URL path, never of query or fragment
// text. A listing URL that merely mentions /cart/ in its query or fragment
// must not be mistaken for the basket page (which would halt the run early).
// This mirrors the HTTP and CDP worlds, which derive checkout from the
// observed URL path and location.pathname respectively.
func TestSimulatedCheckoutFromPathNotQueryOrFragment(t *testing.T) {
	ctx := context.Background()
	w := hardFixtureWorld(t, map[string]string{
		"b-freshmart": hardFreshMartFixture,
	})

	for _, tc := range []struct {
		name     string
		url      string
		checkout bool
	}{
		{
			name:     "listing with cart path in query",
			url:      "http://local/supplier/freshmart?next=/cart/evil",
			checkout: false,
		},
		{
			name:     "listing with cart path in fragment",
			url:      "http://local/supplier/freshmart#/cart/evil",
			checkout: false,
		},
		{
			name:     "listing with cart path in both query and fragment",
			url:      "http://local/supplier/freshmart?next=/cart/evil#/cart/evil",
			checkout: false,
		},
		{
			name:     "real cart path",
			url:      "http://local/cart/freshmart",
			checkout: true,
		},
		{
			name:     "supplier-style cart path",
			url:      "http://local/supplier/freshmart/cart/freshmart",
			checkout: true,
		},
		{
			name:     "real cart path with unrelated query",
			url:      "http://local/cart/freshmart?from=/supplier/freshmart",
			checkout: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap, err := w.Navigate(ctx, tc.url)
			if err != nil {
				t.Fatalf("Navigate(%q): %v", tc.url, err)
			}
			if snap.Supplier != "freshmart" {
				t.Fatalf("Navigate(%q) supplier = %q, want freshmart", tc.url, snap.Supplier)
			}
			if snap.AtCheckout != tc.checkout {
				t.Fatalf("Navigate(%q) AtCheckout = %v, want %v", tc.url, snap.AtCheckout, tc.checkout)
			}
		})
	}
}
