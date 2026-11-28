// Package world defines the narrow browser surface the agents may use.
// There is deliberately no arbitrary click, no JavaScript evaluation and no
// raw HTML access. A chromium implementation and a deterministic simulator
// satisfy the same interface.
package world

import (
	"context"
	"os"

	"github.com/iSundram/cartwright/internal/model"
)

type SupplierInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type World interface {
	Navigate(ctx context.Context, url string) (model.PageSnapshot, error)
	Search(ctx context.Context, query string) (model.PageSnapshot, error)
	Snapshot(ctx context.Context) (model.PageSnapshot, error)
	AddToCart(ctx context.Context, productID string, qty int) (model.PageSnapshot, error)
	Suppliers() []SupplierInfo
	// PriceOf returns the catalogue price for a product ID. It is used to
	// revalidate checkpoint replay against trusted data, not page text.
	PriceOf(productID string) (int64, bool)
	Close() error
}

// New returns the deterministic simulator by default. Set
// CARTWRIGHT_WORLD=cdp (built with -tags cdp) for real Chromium.
func New(kind string, fixturePath string) (World, error) {
	switch kind {
	case "http":
		base := os.Getenv("CARTWRIGHT_SUPPLIER_URL")
		if base == "" {
			base = "http://127.0.0.1:8081"
		}
		return NewHTTP(base, fixturePath)
	case "cdp", "chrome":
		return newCDP(fixturePath)
	default:
		return NewSimulated(fixturePath)
	}
}
