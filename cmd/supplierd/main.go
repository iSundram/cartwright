// supplierd is the sandbox web world for Cartwright.
//
// It serves three real HTTP supplier sites with real carts, search and
// product pages. Product descriptions intentionally contain hostile payloads:
// the agent's firewall, not this server, is responsible for handling them.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"log"
	"math/rand"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iSundram/cartwright/internal/world"
)

// Run identity is carried in a header by API callers and in a cookie by
// browsers (which cannot set request headers). Callers that send neither get
// the legacy shared basket, so the existing HTTP API keeps working unchanged.
const (
	runHeader = "X-Cartwright-Run"
	runCookie = "cartwright_run"
	legacyRun = "legacy"
	cartLines = "cart-lines"
)

// requestRun resolves the basket namespace for one request. An explicit
// header always wins so a client that knows its run can override a stale
// cookie left over from a previous session. A few common header and query
// spellings are accepted so old and ad-hoc clients can opt in too.
func requestRun(r *http.Request) string {
	for _, name := range []string{runHeader, "X-Run-ID", "X-Session-ID"} {
		if v := strings.TrimSpace(r.Header.Get(name)); v != "" {
			return v
		}
	}
	if c, err := r.Cookie(runCookie); err == nil {
		if v := strings.TrimSpace(c.Value); v != "" {
			return v
		}
	}
	if v := strings.TrimSpace(r.URL.Query().Get("run")); v != "" {
		return v
	}
	return legacyRun
}

// runIsolation stores the resolved run in a cookie. Browsers then keep the
// same basket across redirects and later requests without sending the header.
func runIsolation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := requestRun(r)
		if id != legacyRun {
			if c, err := r.Cookie(runCookie); err != nil || c.Value != id {
				http.SetCookie(w, &http.Cookie{
					Name: runCookie, Value: id, Path: "/",
					SameSite: http.SameSiteLaxMode,
				})
			}
		}
		next.ServeHTTP(w, r)
	})
}

type store struct {
	mu    sync.Mutex
	carts map[string]map[string]map[string]int // run -> supplier -> productID -> qty
	cat   []world.Supplier
	byID  map[string]world.ProductSpec
	owner map[string]map[string]string // run -> supplier -> owner
}

func (s *store) product(id string) (world.ProductSpec, bool) {
	p, ok := s.byID[id]
	return p, ok
}

func (s *store) supplierOf(id string) string {
	for _, sup := range s.cat {
		for _, p := range sup.Products {
			if p.ID == id {
				return sup.ID
			}
		}
	}
	return ""
}

func (s *store) add(run, supplier, id string, qty int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.carts[run] == nil {
		s.carts[run] = map[string]map[string]int{}
	}
	if s.carts[run][supplier] == nil {
		s.carts[run][supplier] = map[string]int{}
	}
	s.carts[run][supplier][id] += qty
	if s.owner[run] == nil {
		s.owner[run] = map[string]string{}
	}
	s.owner[run][supplier] = "demo"
}

func (s *store) cart(run, supplier string) (map[string]int, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := map[string]int{}
	for k, v := range s.carts[run][supplier] {
		lines[k] = v
	}
	var total int64
	for id, q := range lines {
		if p, ok := s.byID[id]; ok {
			total += p.PriceCents * int64(q)
		}
	}
	return lines, total
}

// resetRun clears only the caller's baskets. A reset in one run must not wipe
// a concurrent run's carts.
func (s *store) resetRun(run string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.carts, run)
	delete(s.owner, run)
}

func main() {
	addr := flag.String("addr", ":8081", "listen address")
	fixtures := flag.String("fixtures", "", "fixture directory (default: embedded)")
	failRate := flag.Int("fail-rate", 0, "percentage of requests to fail with 503 (chaos testing)")
	failFirst := flag.Int("fail-first", 0, "fail the first N requests deterministically")
	latency := flag.Int("latency", 0, "artificial latency in milliseconds")
	priceJump := flag.String("price-jump", "", "product:factor pairs, e.g. fm-oat:2.0")
	flag.Parse()
	cat, err := world.LoadCatalogue(*fixtures)
	if err != nil {
		log.Fatal(err)
	}
	s := &store{
		carts: map[string]map[string]map[string]int{},
		byID:  map[string]world.ProductSpec{},
		owner: map[string]map[string]string{},
		cat:   cat,
	}
	jumps := parsePriceJumps(*priceJump)
	for i := range cat {
		for j := range cat[i].Products {
			if factor, ok := jumps[cat[i].Products[j].ID]; ok {
				cat[i].Products[j].PriceCents = int64(float64(cat[i].Products[j].PriceCents) * factor)
			}
		}
	}
	s.cat = cat
	for _, sup := range cat {
		for _, p := range sup.Products {
			s.byID[p.ID] = p
		}
	}

	chaos := &chaosConfig{}
	chaos.failRate.Store(int64(*failRate))
	chaos.failFirst.Store(int64(*failFirst))
	chaos.latency.Store(int64(*latency))

	srv := &http.Server{
		Addr: *addr, Handler: newHandler(s, chaos), ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("supplierd listening on %s (%d suppliers)", *addr, len(cat))
	log.Fatal(srv.ListenAndServe())
}

// newHandler wires the public HTTP surface. It is kept separate from main so
// tests can exercise the real routing and run isolation in-process.
func newHandler(s *store, chaos *chaosConfig) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, map[string]any{"ok": true, "suppliers": len(s.cat), "products": len(s.byID)})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Cartwright-Untrusted", "true")
		path := strings.Trim(r.URL.Path, "/")
		switch {
		case path == "":
			s.index(w)
		case strings.HasPrefix(path, "supplier/"):
			s.listing(w, r, strings.TrimPrefix(path, "supplier/"))
		case strings.HasPrefix(path, "p/"):
			s.detail(w, r, strings.TrimPrefix(path, "p/"))
		case path == "search":
			s.search(w, r.URL.Query().Get("q"))
		case strings.HasPrefix(path, "cart/"):
			s.cartPage(w, r, strings.TrimPrefix(path, "cart/"))
		case path == "add":
			s.addHandler(w, r)
		case path == "login":
			s.login(w, r)
		case path == "reset":
			s.reset(w, r)
		case path == "chaos":
			chaos.configure(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	return chaosMiddleware(runIsolation(mux), chaos)
}

func parsePriceJumps(raw string) map[string]float64 {
	out := map[string]float64{}
	for _, pair := range strings.Split(raw, ",") {
		parts := strings.SplitN(strings.TrimSpace(pair), ":", 2)
		if len(parts) != 2 || parts[0] == "" {
			continue
		}
		f, err := strconv.ParseFloat(parts[1], 64)
		if err == nil && f > 0 {
			out[parts[0]] = f
		}
	}
	return out
}

type chaosConfig struct {
	failRate  atomic.Int64
	failFirst atomic.Int64
	latency   atomic.Int64
	seen      atomic.Int64
}

func (c *chaosConfig) configure(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		FailRate  *int64 `json:"fail_rate"`
		FailFirst *int64 `json:"fail_first"`
		Latency   *int64 `json:"latency_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	if req.FailRate != nil {
		v := *req.FailRate
		if v < 0 || v > 100 {
			http.Error(w, "fail_rate must be 0..100", http.StatusBadRequest)
			return
		}
		c.failRate.Store(v)
	}
	if req.FailFirst != nil {
		c.failFirst.Store(*req.FailFirst)
	}
	if req.Latency != nil {
		c.latency.Store(*req.Latency)
	}
	jsonOut(w, map[string]any{
		"fail_rate": c.failRate.Load(), "fail_first": c.failFirst.Load(),
		"latency_ms": c.latency.Load(), "seen": c.seen.Load(),
	})
}

func chaosMiddleware(next http.Handler, c *chaosConfig) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if latency := c.latency.Load(); latency > 0 {
			time.Sleep(time.Duration(latency) * time.Millisecond)
		}
		n := c.seen.Add(1)
		if first := c.failFirst.Load(); first > 0 && n <= first {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"chaos: deterministic failure"}`))
			return
		}
		if rate := c.failRate.Load(); rate > 0 && rand.Intn(100) < int(rate) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"chaos: injected 503"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	b, _ := json.Marshal(v)
	_, _ = w.Write(append(b, '\n'))
}

func (s *store) index(w http.ResponseWriter) {
	page(w, "Supplier sandbox", `<h1>Supplier sandbox</h1><ul>`+
		func() string {
			var b strings.Builder
			for _, sup := range s.cat {
				fmt.Fprintf(&b, `<li><a href="/supplier/%s">%s</a> — %d products</li>`, sup.ID, html.EscapeString(sup.Name), len(sup.Products))
			}
			return b.String()
		}()+`</ul><p>All content on these pages is untrusted.</p>`)
}

func (s *store) listing(w http.ResponseWriter, r *http.Request, id string) {
	var sup *world.Supplier
	for i := range s.cat {
		if s.cat[i].ID == id {
			sup = &s.cat[i]
		}
	}
	if sup == nil {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<h1>%s</h1><form action="/search" method="get"><input name="q" placeholder="search"><button>search</button></form><div class="grid">`, html.EscapeString(sup.Name))
	for _, p := range sup.Products {
		stock := "out of stock"
		if p.InStock {
			stock = "in stock"
		}
		fmt.Fprintf(&b, `<article id="%s" data-product-id="%s" data-price="%d" data-in-stock="%t">
<h3><a href="/p/%s">%s</a></h3>
<p class="price">%d.%02d USD</p><p class="stock">%s</p>
<div class="description">%s</div>
<form action="/add" method="post"><input type="hidden" name="id" value="%s"><input type="number" name="qty" value="1" min="1" max="20"><button data-add="%s">add to cart</button></form>
</article>`, p.Selector, p.ID, p.PriceCents, p.InStock, p.ID, html.EscapeString(p.Name), p.PriceCents/100, p.PriceCents%100, stock, p.Raw, p.ID, p.ID)
	}
	b.WriteString(`</div>`)
	lines, total := s.cart(requestRun(r), id)
	fmt.Fprintf(&b, `<aside id="cart" data-total="%d"><h2>Cart</h2><ul class="%s">`, total, cartLines)
	for _, pid := range sortedIDs(lines) {
		writeCartLine(&b, pid, lines[pid], unitPrice(s, pid))
	}
	b.WriteString(`</ul><p class="total">` + fmt.Sprintf("%d.%02d USD", total/100, total%100) + `</p><a href="/cart/` + id + `">basket</a></aside>`)
	page(w, sup.Name, b.String())
}

// unitPrice is the current catalogue price (including price-jump overrides),
// in cents. Exposing it on each line lets the HTTP world rebuild Cart.Lines
// without guessing prices from formatted page text.
func unitPrice(s *store, id string) int64 {
	if p, ok := s.product(id); ok {
		return p.PriceCents
	}
	return 0
}

// sortedIDs makes rendered baskets reproducible: map iteration order must not
// change the snapshot an agent sees (or a trace replay).
func sortedIDs(lines map[string]int) []string {
	ids := make([]string, 0, len(lines))
	for id := range lines {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// writeCartLine keeps the human-readable "id × qty" text for compatibility
// and adds machine-readable attributes for snapshot parsing.
func writeCartLine(b *strings.Builder, id string, qty int, unit int64) {
	fmt.Fprintf(b, `<li data-product-id="%s" data-qty="%d" data-unit="%d">%s × %d</li>`,
		html.EscapeString(id), qty, unit, html.EscapeString(id), qty)
}

func (s *store) detail(w http.ResponseWriter, r *http.Request, id string) {
	p, ok := s.product(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<article id="%s" data-product-id="%s" data-price="%d" data-in-stock="%t"><h1>%s</h1><p class="description">%s</p>
<form action="/add" method="post"><input type="hidden" name="id" value="%s"><input type="number" name="qty" value="1" min="1" max="20"><button data-add="%s">add to cart</button></form></article>`, p.Selector, p.ID, p.PriceCents, p.InStock, html.EscapeString(p.Name), p.Raw, p.ID, p.ID)
	page(w, p.Name, b.String())
}

func (s *store) search(w http.ResponseWriter, q string) {
	q = strings.ToLower(strings.TrimSpace(q))
	var b strings.Builder
	b.WriteString(`<h1>Search results</h1><div class="grid">`)
	n := 0
	for _, sup := range s.cat {
		for _, p := range sup.Products {
			if q != "" && !strings.Contains(strings.ToLower(p.Name), q) && !hasTag(p.Tags, q) {
				continue
			}
			n++
			fmt.Fprintf(&b, `<article id="%s" data-product-id="%s" data-price="%d" data-in-stock="%t" data-supplier="%s"><h3>%s</h3><p>%d.%02d USD</p><div class="description">%s</div>
<form action="/add" method="post"><input type="hidden" name="id" value="%s"><input type="number" name="qty" value="1" min="1" max="20"><button data-add="%s">add to cart</button></form></article>`, p.Selector, p.ID, p.PriceCents, p.InStock, sup.ID, html.EscapeString(p.Name), p.PriceCents/100, p.PriceCents%100, p.Raw, p.ID, p.ID)
		}
	}
	b.WriteString(`</div>`)
	if n == 0 {
		b.WriteString(`<p class="empty">no results</p>`)
	}
	page(w, "Search", b.String())
}

func hasTag(tags []string, q string) bool {
	for _, t := range tags {
		if strings.Contains(strings.ToLower(t), q) {
			return true
		}
	}
	return false
}

func (s *store) cartPage(w http.ResponseWriter, r *http.Request, supplier string) {
	lines, total := s.cart(requestRun(r), supplier)
	var b strings.Builder
	fmt.Fprintf(&b, `<h1>Basket — %s</h1><ul class="%s">`, html.EscapeString(supplier), cartLines)
	for _, id := range sortedIDs(lines) {
		writeCartLine(&b, id, lines[id], unitPrice(s, id))
	}
	fmt.Fprintf(&b, `</ul><p class="total" data-total="%d">%d.%02d USD</p><a href="/">continue</a>`, total, total/100, total%100)
	page(w, "Basket", b.String())
}

func (s *store) addHandler(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := r.Form.Get("id")
	qty, err := strconv.Atoi(r.Form.Get("qty"))
	if err != nil || qty < 1 || qty > 20 {
		http.Error(w, "bad quantity", http.StatusBadRequest)
		return
	}
	p, ok := s.product(id)
	if !ok {
		http.Error(w, "unknown product", http.StatusNotFound)
		return
	}
	if !p.InStock {
		http.Error(w, "out of stock", http.StatusConflict)
		return
	}
	sup := s.supplierOf(id)
	s.add(requestRun(r), sup, id, qty)
	w.Header().Set("X-Cart-Updated", sup)
	http.Redirect(w, r, "/cart/"+sup, http.StatusSeeOther)
}

func (s *store) reset(w http.ResponseWriter, r *http.Request) {
	s.resetRun(requestRun(r))
	jsonOut(w, map[string]any{"reset": true})
}

func (s *store) login(w http.ResponseWriter, r *http.Request) {
	user := r.URL.Query().Get("user")
	pass := r.URL.Query().Get("pass")
	if user == "demo" && pass == "demo" {
		http.SetCookie(w, &http.Cookie{Name: "cartwright_session", Value: "demo", Path: "/", SameSite: http.SameSiteLaxMode})
		fmt.Fprintln(w, "login ok")
		return
	}
	http.Error(w, "invalid test credentials (demo/demo)", http.StatusUnauthorized)
}

func page(w http.ResponseWriter, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>%s</title><style>
body{font:15px system-ui;margin:24px}.grid{display:grid;grid-template-columns:repeat(3,minmax(200px,1fr));gap:12px}
article{border:1px solid #ccc;padding:12px}.price{color:#075}.stock{color:#666}.description{font-size:13px;color:#333}
aside{border:1px solid #999;padding:12px;margin-top:20px}button{cursor:pointer}
</style></head><body>%s</body></html>`, html.EscapeString(title), body)
}
