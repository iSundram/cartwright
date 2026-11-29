package world

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The short ID "fresh" is a prefix of "freshmart". Routing that used
// strings.Contains(url, id) let the short fixture hijack every FreshMart page.
const (
	hardFreshFixture = `{"id":"fresh","name":"Fresh","url":"http://local/supplier/fresh",` +
		`"products":[{"id":"fr-oat","name":"Fresh Oat","price_cents":100,"in_stock":true,` +
		`"selector":"#fr-oat","tags":["oat"],"raw":"fresh oat"}]}`
	hardFreshMartFixture = `{"id":"freshmart","name":"FreshMart","url":"http://local/supplier/freshmart",` +
		`"products":[{"id":"fm2-oat","name":"FreshMart Oat","price_cents":200,"in_stock":true,` +
		`"selector":"#fm2-oat","tags":["oat"],"raw":"freshmart oat"}]}`
	hardOddURLFixture = `{"id":"odd","name":"Odd","url":"http://odd.test/shop",` +
		`"products":[{"id":"odd-1","name":"Odd Thing","price_cents":300,"in_stock":true,` +
		`"selector":"#odd-1","raw":"odd thing"}]}`
)

func hardFixtureWorld(t *testing.T, files map[string]string) World {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w, err := NewSimulated(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func TestHardSimulatedRoutesByExactPathSegment(t *testing.T) {
	ctx := context.Background()
	w := hardFixtureWorld(t, map[string]string{
		"a-fresh":     hardFreshFixture,
		"b-freshmart": hardFreshMartFixture,
	})

	cases := []struct {
		name     string
		url      string
		wantID   string
		wantProd string
		checkout bool
		wantErr  bool
	}{
		{"short id listing", "http://local/supplier/fresh", "fresh", "fr-oat", false, false},
		{"long id listing", "http://local/supplier/freshmart", "freshmart", "fm2-oat", false, false},
		{"long id with trailing slash", "http://local/supplier/freshmart/", "freshmart", "fm2-oat", false, false},
		{"long id product page", "http://local/supplier/freshmart/fm2-oat", "freshmart", "fm2-oat", false, false},
		{"long id cart page", "http://local/supplier/freshmart/cart/freshmart", "freshmart", "fm2-oat", true, false},
		{"engine cart url", "http://local/cart/freshmart", "freshmart", "fm2-oat", true, false},
		{"short id cart url", "http://local/cart/fresh", "fresh", "fr-oat", true, false},
		{"substring only path", "http://local/supplier/freshmartish", "", "", false, true},
		{"id only in query string", "http://local/search?q=freshmart", "", "", false, true},
		{"id only in host", "http://freshmart.test/supplier/other", "", "", false, true},
		{"unknown supplier", "http://local/supplier/unknown", "", "", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			snap, err := w.Navigate(ctx, c.url)
			if c.wantErr {
				if err == nil {
					t.Fatalf("Navigate(%q) = %+v, want an error", c.url, snap)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if snap.Supplier != c.wantID {
				t.Fatalf("Navigate(%q) supplier = %q, want %q", c.url, snap.Supplier, c.wantID)
			}
			if len(snap.Products) != 1 || snap.Products[0].ID != c.wantProd {
				t.Fatalf("Navigate(%q) products = %+v, want only %q", c.url, snap.Products, c.wantProd)
			}
			if snap.AtCheckout != c.checkout {
				t.Fatalf("Navigate(%q) AtCheckout = %v, want %v", c.url, snap.AtCheckout, c.checkout)
			}
		})
	}
}

func TestHardSimulatedExactFixtureURLStillMatches(t *testing.T) {
	ctx := context.Background()
	w := hardFixtureWorld(t, map[string]string{"odd": hardOddURLFixture})

	snap, err := w.Navigate(ctx, "http://odd.test/shop")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Supplier != "odd" || len(snap.Products) != 1 || snap.Products[0].ID != "odd-1" {
		t.Fatalf("exact fixture URL not routed: %+v", snap)
	}
	if _, err := w.Navigate(ctx, "http://odd.test/shop-x"); err == nil {
		t.Fatal("a near-miss of the fixture URL must not route to it")
	}
}

func TestHardSimulatedCurrentPageFollowsExactRoute(t *testing.T) {
	ctx := context.Background()
	w := hardFixtureWorld(t, map[string]string{
		"a-fresh":     hardFreshFixture,
		"b-freshmart": hardFreshMartFixture,
	})

	if _, err := w.Navigate(ctx, "http://local/supplier/freshmart"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Navigate(ctx, "http://local/supplier/fresh"); err != nil {
		t.Fatal(err)
	}
	snap, err := w.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Supplier != "fresh" || len(snap.Products) != 1 || snap.Products[0].ID != "fr-oat" {
		t.Fatalf("current page after exact routing = %+v", snap)
	}
}
