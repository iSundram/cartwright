package tests

import (
	"path/filepath"
	"testing"

	"github.com/iSundram/cartwright/internal/memory"
)

func TestMemoryDetectsPriceJumpAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.json")
	s, err := memory.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if f := s.Observe("fm-oat", 100); f != nil {
		t.Fatalf("first observation should not be a jump: %+v", f)
	}
	f := s.Observe("fm-oat", 200)
	if f == nil || f.Kind != "price-jump" || f.Severity != "warn" {
		t.Fatalf("expected price-jump finding: %+v", f)
	}
	if f2 := s.Observe("fm-oat", 205); f2 != nil {
		t.Fatalf("small changes should not trip: %+v", f2)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := memory.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := reloaded.Entries()["fm-oat"]
	if !ok || entry.Observed != 3 || entry.Price != 205 {
		t.Fatalf("bad persisted entry: %+v %v", entry, ok)
	}
}
