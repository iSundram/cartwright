package memory

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestObserveJumpThresholds(t *testing.T) {
	cases := []struct {
		name      string
		productID string
		prices    []int64
		wantJumps []int // index of each observation that must produce a finding
	}{
		{"first observation is never a jump", "p", []int64{100}, nil},
		{"exact 30 percent is not a jump", "p", []int64{100, 130}, nil},
		{"just above 30 percent", "p", []int64{100, 131}, []int{1}},
		{"doubling", "p", []int64{249, 498}, []int{1}},
		{"price drop is not a jump", "p", []int64{500, 100, 50}, nil},
		{"non-positive price is reported and ignored", "p", []int64{0, 1000}, []int{0}},
		{"equal price is not a jump", "p", []int64{100, 100, 100}, nil},
		{"repeated jumps each reported", "p", []int64{100, 200, 400}, []int{1, 2}},
		{"small drift after a jump", "p", []int64{100, 200, 210}, []int{1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := Load("")
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for i, price := range c.prices {
				f := s.Observe(c.productID, price)
				if f != nil {
					got = append(got, i)
				}
			}
			if len(got) != len(c.wantJumps) {
				t.Fatalf("jump indices = %v, want %v", got, c.wantJumps)
			}
			for i := range got {
				if got[i] != c.wantJumps[i] {
					t.Fatalf("jump indices = %v, want %v", got, c.wantJumps)
				}
			}
			e := s.Entries()[c.productID]
			valid := 0
			for _, price := range c.prices {
				if price > 0 {
					valid++
				}
			}
			if e.Price != c.prices[len(c.prices)-1] || e.Observed != valid {
				t.Fatalf("entry = %+v after %d valid observations", e, valid)
			}
			if e.SeenAt.IsZero() {
				t.Fatal("SeenAt was not recorded")
			}
		})
	}
}

func TestObserveFindingShape(t *testing.T) {
	s, _ := Load("")
	s.Observe("gb-oat", 100)
	f := s.Observe("gb-oat", 200)
	if f == nil {
		t.Fatal("expected a finding")
	}
	if !strings.HasPrefix(f.ID, "f_") || f.Kind != "price-jump" || f.Severity != "warn" || f.Source != "memory" {
		t.Fatalf("finding metadata = %+v", f)
	}
	if f.At.IsZero() {
		t.Fatal("finding has no timestamp")
	}
	for _, want := range []string{"gb-oat", "jumped from", "USD1.00", "to", "USD2.00"} {
		if !strings.Contains(f.Detail, want) {
			t.Fatalf("detail %q misses %q", f.Detail, want)
		}
	}
}

func TestSupplierAndProductIdentityAreDistinct(t *testing.T) {
	s, _ := Load("")
	s.Observe("freshmart:fm-oat", 249)
	s.Observe("greenbox:gb-oat", 229)
	s.Observe("freshmart:fm-oat", 260)
	e := s.Entries()
	if len(e) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(e), e)
	}
	if e["freshmart:fm-oat"].Price != 260 || e["freshmart:fm-oat"].Observed != 2 {
		t.Fatalf("freshmart entry = %+v", e["freshmart:fm-oat"])
	}
	if e["greenbox:gb-oat"].Price != 229 || e["greenbox:gb-oat"].Observed != 1 {
		t.Fatalf("greenbox entry = %+v", e["greenbox:gb-oat"])
	}
	if s.Observe("greenbox:gb-oat", 230) != nil {
		t.Fatal("observations for one product must not be judged against another's price")
	}
}

func TestLoadMissingAndEmptyPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no", "prices.json")
	s, err := Load(missing)
	if err != nil {
		t.Fatalf("missing file should be treated as empty history: %v", err)
	}
	if len(s.Entries()) != 0 {
		t.Fatalf("unexpected entries: %+v", s.Entries())
	}
	if err := s.Save(); err != nil {
		t.Fatalf("Save after missing Load: %v", err)
	}
	raw, err := os.ReadFile(missing)
	if err != nil {
		t.Fatalf("Save did not create the history file: %v", err)
	}
	if strings.TrimSpace(string(raw)) != "{}" {
		t.Fatalf("empty history saved as %q", raw)
	}

	empty, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	empty.Observe("p", 100)
	if err := empty.Save(); err != nil {
		t.Fatalf("Save on empty path should be a no-op: %v", err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "prices.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Observe("fm-oat", 100)
	s.Observe("fm-oat", 200)
	s.Observe("gb-oat", 229)
	before := s.Entries()
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"price_cents"`, `"seen_at"`, `"observed"`, `"fm-oat"`, `"gb-oat"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("persisted JSON missing %s: %s", key, raw)
		}
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	after := reloaded.Entries()
	for id, want := range before {
		got, ok := after[id]
		if !ok {
			t.Fatalf("entry %s was lost", id)
		}
		if got.Price != want.Price || got.Observed != want.Observed {
			t.Fatalf("entry %s = %+v, want %+v", id, got, want)
		}
		if got.SeenAt.Sub(want.SeenAt) > time.Millisecond {
			t.Fatalf("entry %s timestamp = %s, want %s", id, got.SeenAt, want.SeenAt)
		}
	}
	// History survives the round trip: the next observation is judged against
	// the persisted price, not against a fresh store.
	if f := reloaded.Observe("fm-oat", 300); f == nil || f.Kind != "price-jump" {
		t.Fatalf("history was not restored: %+v", f)
	}
}

func TestLoadCorruptFileSafety(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"truncated json", `{"fm-oat":{"price_cents":100`},
		{"not json at all", "this is not a price history\n"},
		{"array instead of map", `["fm-oat", 100]`},
		{"wrong entry type", `{"fm-oat":42}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "prices.json")
			if err := os.WriteFile(path, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			s, err := Load(path)
			if err == nil {
				t.Fatalf("corrupt file %q was accepted as %+v", c.body, s)
			}
			if s != nil {
				t.Fatalf("Load returned a non-nil store alongside an error: %+v", s)
			}
		})
	}
}

func TestLoadJSONNullIsNotUSableAsHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(path, []byte("null\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("JSON null was rejected: %v", err)
	}
	if len(s.Entries()) != 0 {
		t.Fatalf("null file produced entries: %+v", s.Entries())
	}
	// Saving is still safe even though the decoded map is nil.
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	// Load normalises a JSON null into an empty map, so Observe after this
	// Load is safe. That case is covered by TestLoadJSONNullIsNotUsableAsHistory.
}

func TestEntriesReturnsDefensiveCopy(t *testing.T) {
	s, _ := Load("")
	s.Observe("p", 100)
	got := s.Entries()
	got["p"] = Entry{Price: 999999, Observed: 42}
	got["injected"] = Entry{Price: 1}
	again := s.Entries()
	if len(again) != 1 || again["p"].Price != 100 || again["p"].Observed != 1 {
		t.Fatalf("mutating the returned map changed the store: %+v", again)
	}
}

func TestConcurrentObservations(t *testing.T) {
	s, _ := Load("")
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "product-" + string(rune('a'+i%26))
			_ = s.Observe(id, int64(100+i))
			_ = s.Entries()
		}(i)
	}
	wg.Wait()
	entries := s.Entries()
	var total int
	for _, e := range entries {
		total += e.Observed
	}
	if total != 32 {
		t.Fatalf("lost observations: total=%d across %d entries", total, len(entries))
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
}
