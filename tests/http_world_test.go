package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/iSundram/cartwright/internal/world"
)

func TestHTTPWorldRetriesTransientFailures(t *testing.T) {
	var searches atomic.Int32
	page := `<html><title>Search</title><body><article id="x" data-product-id="fm-oat" data-price="249" data-in-stock="true" data-supplier="freshmart"><h3>Oat Milk</h3><div class="description">clean</div></article><aside id="cart" data-total="0"></aside></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reset", "/login":
			w.WriteHeader(http.StatusOK)
		case "/search":
			if searches.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(page))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	w, err := world.NewHTTP(srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := w.Search(context.Background(), "oat")
	if err != nil {
		t.Fatalf("HTTP world did not recover from two 503s: %v", err)
	}
	if len(snap.Products) != 1 || snap.Products[0].ID != "fm-oat" {
		t.Fatalf("unexpected snapshot: %+v", snap.Products)
	}
	if searches.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", searches.Load())
	}
}
