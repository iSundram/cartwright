package tests

import (
	"context"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/world"
)

func TestSimulatedWorldTransitions(t *testing.T) {
	ctx := context.Background()
	w, err := world.NewSimulated("")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	snap, err := w.Navigate(ctx, "http://local/supplier/freshmart")
	if err != nil || len(snap.Products) != 5 {
		t.Fatalf("bad navigate: %v %+v", err, snap)
	}
	found, err := w.Search(ctx, "oat")
	if err != nil || len(found.Products) != 3 {
		t.Fatalf("bad search: %v %+v", err, found)
	}
	for _, p := range found.Products {
		if !strings.Contains(strings.ToLower(p.Name), "oat") {
			t.Fatalf("search returned unrelated product %s", p.Name)
		}
	}

	added, err := w.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	if added.Cart.Total.Cents != 498 || len(added.Cart.Lines) != 1 {
		t.Fatalf("bad cart: %+v", added.Cart)
	}

	if _, err := w.AddToCart(ctx, "fm-bananas", 1); err == nil {
		t.Fatal("out-of-stock product must be rejected")
	}
	if _, err := w.AddToCart(ctx, "fm-oat", 0); err == nil {
		t.Fatal("zero quantity must be rejected")
	}
	if _, err := w.Navigate(ctx, "http://local/supplier/unknown"); err == nil {
		t.Fatal("unknown supplier must be rejected")
	}
}
