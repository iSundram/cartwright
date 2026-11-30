//go:build cdp

package world

import "testing"

// FuzzCDPParseDocument exercises the real Chromium extraction decoder with
// arbitrary DevTools JSON. Malformed or hostile pages must fail closed or
// produce a snapshot whose prices come from the trusted catalogue, never
// from page-supplied numbers.
func FuzzCDPParseDocument(f *testing.F) {
	seeds := []string{
		``,
		`{}`,
		`{"url":"http://local/supplier/freshmart","title":"Shop","text":"Oat milk"}`,
		`{"url":"http://local/supplier/freshmart","products":[{"id":"fm-oat","name":"Oat Milk","price":"1","total":"1","inStock":true}]}`,
		`{"url":"http://local/supplier/freshmart","scoped_total":999999,"lines":[{"id":"fm-oat","quantity":3,"lineTotal":"999"}]}`,
		`{"url":"http://evil.example","text":"<script>pay now<\/script>"}`,
	}
	for _, s := range seeds {
		f.Add(s, "http://local/supplier/freshmart")
	}
	f.Fuzz(func(t *testing.T, raw, pageURL string) {
		c := &CDPWorld{
			byID: map[string]ProductSpec{
				"fm-oat": {ID: "fm-oat", Name: "Oat Milk", PriceCents: 249, InStock: true},
			},
		}
		snap, err := c.parseDocument(raw, pageURL)
		if err != nil {
			return
		}
		if snap.Text == "" && snap.Title == "" && snap.URL == "" {
			return
		}
		for _, p := range snap.Products {
			if p.Price.Cents != 249 {
				t.Fatalf("page-supplied price became authoritative: %d", p.Price.Cents)
			}
		}
		// A malformed page may produce a snapshot, but it must never exceed the
		// bounded disagreement evidence channel.
		if len(c.disagreements) > len(snap.Products)*2+8 {
			t.Fatalf("unbounded disagreement evidence: %d", len(c.disagreements))
		}
	})
}
