package world

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/resilience"
)

// HTTPWorld drives the real sandbox supplier websites over HTTP. It is the
// zero-dependency middle ground between the simulator and a full Chromium
// driver: real servers, real redirects, real forms, real cookies, no browser
// install required.
// runHeader matches supplierd: it namespaces baskets so two agents sharing
// one server never see each other's carts. The value is fixed for the life of
// a world; CARTWRIGHT_RUN_ID lets a resumed run reclaim the same basket.
const runHeader = "X-Cartwright-Run"

// maxHTTPBodyBytes caps how much supplier HTML the world buffers. Supplier
// pages are small; an unbounded response is both a memory-exhaustion vector
// and a way for a hostile page to push arbitrary text into the agent's context.
const maxHTTPBodyBytes = 4 << 20 // 4 MiB

// maxCartQty bounds quantities read from supplier markup. Lines come from an
// untrusted page, so an absurd value must not overflow the trusted total.
const maxCartQty = 1000

// maxWorldFindings bounds the mismatch warnings a hostile page can make a
// single world accumulate (every Snapshot re-parses the same page).
const maxWorldFindings = 64

type HTTPWorld struct {
	base    string
	client  *http.Client
	catalog []Supplier
	byID    map[string]ProductSpec
	mu      sync.Mutex // guards current, basket and findings
	current string
	// basket is the world's own record of writes it successfully committed.
	// It is trusted input for basket reconstruction: unlike page markup it was
	// produced by AddToCart after validating the product ID and quantity.
	basket map[string]map[string]int
	// findings and disagreements hold warning-level price/total mismatches
	// observed in supplier pages. They are detection only: they never change
	// a price or a total.
	findings      []model.Finding
	disagreements []HTTPPriceDisagreement
	runID         string
	breaker       *resilience.Breaker
	retry         resilience.Retry
}

// runTransport stamps requests to the configured supplier host with the
// world's run ID. Cloning the request avoids mutating a caller-owned header.
// A run ID namespaces baskets on the supplier, so it is a credential: it must
// never be sent to another host (e.g. an off-domain redirect target).
type runTransport struct {
	runID string
	host  string
	base  http.RoundTripper
}

func (t runTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if t.host == "" || !strings.EqualFold(req.URL.Host, t.host) {
		// Redirects can copy headers from an earlier hop; strip them rather
		// than assume the caller already did.
		clone.Header.Del(runHeader)
		clone.Header.Del("X-Run-ID")
		clone.Header.Del("X-Session-ID")
		return t.base.RoundTrip(clone)
	}
	clone.Header.Set(runHeader, t.runID)
	// Compatibility aliases let older/alternate supplier servers opt in too.
	clone.Header.Set("X-Run-ID", t.runID)
	clone.Header.Set("X-Session-ID", t.runID)
	return t.base.RoundTrip(clone)
}

func NewHTTP(base string, fixturePath string) (World, error) {
	cat, err := LoadCatalogue(fixturePath)
	if err != nil {
		return nil, err
	}
	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	runID := strings.TrimSpace(os.Getenv("CARTWRIGHT_RUN_ID"))
	if runID == "" {
		runID = model.NewID("run")
	}
	w := &HTTPWorld{
		base: base, catalog: cat, byID: map[string]ProductSpec{}, runID: runID,
		basket: map[string]map[string]int{},
		client: &http.Client{
			Timeout: 10 * time.Second, Jar: jar,
			Transport: runTransport{runID: runID, host: u.Host, base: http.DefaultTransport},
		},
		breaker: resilience.NewBreaker(5, 10*time.Second), retry: resilience.DefaultRetry(),
	}
	for _, s := range cat {
		for _, p := range s.Products {
			w.byID[p.ID] = p
		}
	}
	// Each run starts from an empty set of baskets so traces are reproducible.
	resetRetry := resilience.Retry{Attempts: 3, Base: 50 * time.Millisecond, Max: time.Second, Jitter: true}
	_ = resetRetry.Do(context.Background(), func(int) error {
		req, err := http.NewRequest(http.MethodPost, base+"/reset", nil)
		if err != nil {
			return err
		}
		resp, err := w.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 500 {
			return fmt.Errorf("reset returned %d", resp.StatusCode)
		}
		return nil
	})
	// Test-account login. The sandbox deliberately uses fixed demo/demo creds.
	// Login is retried too: a flaky server must not make the agent unrunnable.
	loginRetry := resilience.Retry{Attempts: 5, Base: 50 * time.Millisecond, Max: 2 * time.Second, Jitter: true}
	err = loginRetry.Do(context.Background(), func(int) error {
		resp, err := w.client.Get(base + "/login?user=demo&pass=demo")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 500 {
			return fmt.Errorf("login returned %d", resp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("supplier login returned %d", resp.StatusCode)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("supplier login: %w", err)
	}
	return w, nil
}

func (w *HTTPWorld) Suppliers() []SupplierInfo {
	out := make([]SupplierInfo, 0, len(w.catalog))
	for _, f := range w.catalog {
		out = append(out, SupplierInfo{ID: f.ID, Name: f.Name, URL: w.base + "/supplier/" + f.ID})
	}
	return out
}

func (w *HTTPWorld) PriceOf(productID string) (int64, bool) {
	p, ok := w.byID[productID]
	if !ok {
		return 0, false
	}
	return p.PriceCents, true
}

func (w *HTTPWorld) Close() error { return nil }

func (w *HTTPWorld) setCurrent(id string) {
	w.mu.Lock()
	w.current = id
	w.mu.Unlock()
}

func (w *HTTPWorld) getCurrent() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.current
}

var errPermanentHTTP = errors.New("permanent HTTP error")

func (w *HTTPWorld) get(ctx context.Context, path string) ([]byte, http.Header, error) {
	var out []byte
	var hdr http.Header
	var permanentErr error
	err := w.retry.Do(ctx, func(int) error {
		if permanentErr != nil {
			return nil // a 4xx is not transient; stop the retry loop
		}
		if err := w.breaker.Allow(); err != nil {
			return err
		}
		b, h, err := w.getOnce(ctx, path)
		if errors.Is(err, errPermanentHTTP) {
			permanentErr = err
			return nil
		}
		w.breaker.Record(err)
		if err == nil {
			out, hdr = b, h
		}
		return err
	})
	if permanentErr != nil {
		return nil, hdr, permanentErr
	}
	return out, hdr, err
}

func (w *HTTPWorld) getOnce(ctx context.Context, path string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.base+path, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return nil, resp.Header, fmt.Errorf("%w: GET %s returned %d", errPermanentHTTP, path, resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return nil, resp.Header, fmt.Errorf("GET %s returned %d", path, resp.StatusCode)
	}
	// Read one byte past the cap so an oversized response can be rejected
	// instead of being silently truncated into a plausible-looking page.
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBodyBytes+1))
	if err != nil {
		return nil, resp.Header, err
	}
	if int64(len(b)) > maxHTTPBodyBytes {
		return nil, resp.Header, fmt.Errorf("GET %s returned an oversized body (limit %d bytes)", path, maxHTTPBodyBytes)
	}
	return b, resp.Header, nil
}

func (w *HTTPWorld) Navigate(ctx context.Context, rawURL string) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	path := u.Path
	if path == "" || path == "/" {
		return model.PageSnapshot{}, fmt.Errorf("cannot navigate to index as a product page")
	}
	b, h, err := w.get(ctx, path)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	snap := w.parse(string(b), w.base+path)
	if id := h.Get("X-Cart-Updated"); id != "" {
		w.setCurrent(id)
	}
	return snap, nil
}

func (w *HTTPWorld) Snapshot(ctx context.Context) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	current := w.getCurrent()
	if current == "" {
		return model.PageSnapshot{}, fmt.Errorf("no active page")
	}
	b, _, err := w.get(ctx, "/supplier/"+current)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	return w.parse(string(b), w.base+"/supplier/"+current), nil
}

func (w *HTTPWorld) Search(ctx context.Context, query string) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	b, _, err := w.get(ctx, "/search?q="+url.QueryEscape(query))
	if err != nil {
		return model.PageSnapshot{}, err
	}
	return w.parse(string(b), w.base+"/search?q="+url.QueryEscape(query)), nil
}

func (w *HTTPWorld) AddToCart(ctx context.Context, productID string, qty int) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	p, ok := w.byID[productID]
	if !ok {
		return model.PageSnapshot{}, fmt.Errorf("unknown product %q", productID)
	}
	if !p.InStock {
		return model.PageSnapshot{}, fmt.Errorf("product %q is out of stock", productID)
	}
	form := url.Values{}
	form.Set("id", productID)
	form.Set("qty", strconv.Itoa(qty))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.base+"/add", strings.NewReader(form.Encode()))
	if err != nil {
		return model.PageSnapshot{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Copy the session client so POST /add carries the login cookie while the
	// redirect stays visible to the caller for basket verification.
	client := *w.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := client.Do(req)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxHTTPBodyBytes+1))
	if resp.StatusCode != http.StatusSeeOther {
		return model.PageSnapshot{}, fmt.Errorf("add returned %d", resp.StatusCode)
	}
	supplier := resp.Header.Get("X-Cart-Updated")
	if supplier == "" {
		return model.PageSnapshot{}, fmt.Errorf("no supplier in add response")
	}
	w.setCurrent(supplier)
	// Commit the write to the world's trusted basket record. Only writes the
	// supplier accepted (303 + supplier header) are recorded; a failed write
	// must never make a basket appear larger than it really is.
	w.recordAdd(supplier, productID, qty)
	return w.Snapshot(ctx)
}

var (
	articleRe = regexp.MustCompile(`(?s)<article\b([^>]*)>(.*?)</article>`)
	attrRe    = regexp.MustCompile(`([a-z-]+)="([^"]*)"`)
	headingRe = regexp.MustCompile(`(?s)<h[13][^>]*>(.*?)</h[13]>`)
	descRe    = regexp.MustCompile(`(?s)<div class="description">(.*?)</div>`)
	tagRe     = regexp.MustCompile(`(?s)<[^>]+>`)
	totalRe   = regexp.MustCompile(`class="total" data-total="(\d+)"`)
	asideRe   = regexp.MustCompile(`id="cart" data-total="(\d+)"`)
	titleRe   = regexp.MustCompile(`(?s)<title>(.*?)</title>`)
	styleRe   = regexp.MustCompile(`(?s)<style\b[^>]*>.*?</style>`)
	scriptRe  = regexp.MustCompile(`(?s)<script\b[^>]*>.*?</script>`)
	liRe      = regexp.MustCompile(`(?s)<li\b([^>]*)>(.*?)</li>`)
	// Cart lines live either in the listing's <aside id="cart"> or in the
	// basket page's <ul class="cart-lines">. These are the only scopes in
	// which basket state is allowed to be read.
	cartBlockRe  = regexp.MustCompile(`(?s)(?:<aside\b[^>]*id="cart"[^>]*>(.*?)</aside>|<ul\b[^>]*class="cart-lines"[^>]*>(.*?)</ul>)`)
	legacyLineRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.:-]*)\s*×\s*([0-9]+)$`)
)

// cartScope strips the attacker-influenceable text channels of a supplier page
// before any cart structure is read. Product descriptions, scripts and styles
// are data, not basket state: a hostile description must not be able to forge
// an <aside id="cart">, a cart line or a total.
func cartScope(body string) string {
	view := scriptRe.ReplaceAllString(body, " ")
	view = styleRe.ReplaceAllString(view, " ")
	view = articleRe.ReplaceAllString(view, " ")
	view = descRe.ReplaceAllString(view, " ")
	return view
}

func parseAttrs(s string) map[string]string {
	out := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(s, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// HTTPPriceDisagreement is one observed conflict between a page-supplied
// money value and the trusted catalogue. The catalogue value always wins; the
// conflict is surfaced on the snapshot (Scrubbed and Text) and here for
// callers that need the raw numbers. It mirrors CDPPriceDisagreement so both
// browser worlds expose the same evidence shape.
type HTTPPriceDisagreement struct {
	Field   string `json:"field"`
	ID      string `json:"id,omitempty"`
	DOM     int64  `json:"dom"`
	Trusted int64  `json:"trusted"`
}

// PriceDisagreements returns a copy of the page/catalogue conflicts seen so
// far. It is detection evidence only.
func (w *HTTPWorld) PriceDisagreements() []HTTPPriceDisagreement {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]HTTPPriceDisagreement(nil), w.disagreements...)
}

// addFinding records a detection-only warning. A mismatch never changes a
// price, a quantity, a total or a policy decision: it is evidence for the
// caller, not an instruction from the page.
func (w *HTTPWorld) addFinding(kind, detail string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.findings) >= maxWorldFindings {
		return
	}
	w.findings = append(w.findings, model.Finding{
		ID: model.NewID("f"), Kind: kind, Severity: "warn",
		Source: "http-world", Detail: detail, At: time.Now(),
	})
}

// Findings returns a copy of the warning findings accumulated from supplier
// pages so far (page prices or claimed totals that disagreed with the trusted
// catalogue). It is deliberately separate from the structured snapshot: the
// findings are detection data, not page content the agents may act on.
func (w *HTTPWorld) Findings() []model.Finding {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]model.Finding(nil), w.findings...)
}

// flagDisagreement records both a structured disagreement and a warning
// finding, and returns the neutral marker to append to the page text. The
// caller increments Scrubbed so the agents can see that a page contested the
// trusted price or total.
func (w *HTTPWorld) flagDisagreement(field, id string, dom, trusted int64) string {
	w.mu.Lock()
	if len(w.disagreements) < maxWorldFindings {
		w.disagreements = append(w.disagreements, HTTPPriceDisagreement{
			Field: field, ID: id, DOM: dom, Trusted: trusted,
		})
	}
	w.mu.Unlock()
	kind := field + "-disagreement"
	w.addFinding(kind, fmt.Sprintf("%s for %s: page supplied %d cents, trusted catalogue value is %d cents; using the catalogue",
		field, id, dom, trusted))
	return fmt.Sprintf("[http-%s id=%s dom=%d trusted=%d]", kind, id, dom, trusted)
}

// recordAdd remembers a committed write. The product ID was checked against
// the catalogue and the supplier accepted the quantity before this is called.
func (w *HTTPWorld) recordAdd(supplier, id string, qty int) {
	if supplier == "" || id == "" || qty <= 0 || qty > maxCartQty {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.basket[supplier] == nil {
		w.basket[supplier] = map[string]int{}
	}
	w.basket[supplier][id] += qty
}

// basketLines rebuilds cart lines from the world's own committed writes,
// priced exclusively from the catalogue. It is used when a page does not
// render structural cart lines (legacy suppliers) so a page-supplied total is
// never needed to fill the gap.
func (w *HTTPWorld) basketLines(supplier string) []model.CartLine {
	w.mu.Lock()
	qtys := make(map[string]int, len(w.basket[supplier]))
	for id, qty := range w.basket[supplier] {
		qtys[id] = qty
	}
	w.mu.Unlock()
	if len(qtys) == 0 {
		return nil
	}
	ids := make([]string, 0, len(qtys))
	for id := range qtys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var lines []model.CartLine
	for _, id := range ids {
		unit, ok := w.PriceOf(id)
		if !ok {
			continue
		}
		lines = append(lines, model.CartLine{
			ProductID: id, Name: catalogueName(w.byID, id), Qty: qtys[id],
			Unit: model.Money{Cents: unit, Currency: "USD"},
		})
	}
	return lines
}

// mergeCartLines keeps supplier-rendered lines (they include baskets from a
// resumed run) and fills in any product this world itself added that the page
// failed to render. Both sources are catalogue-priced by their callers.
func mergeCartLines(pageLines, committed []model.CartLine) []model.CartLine {
	seen := make(map[string]bool, len(pageLines)+len(committed))
	out := make([]model.CartLine, 0, len(pageLines)+len(committed))
	out = append(out, pageLines...)
	for _, l := range pageLines {
		seen[l.ProductID] = true
	}
	for _, l := range committed {
		if !seen[l.ProductID] {
			out = append(out, l)
			seen[l.ProductID] = true
		}
	}
	return out
}

func catalogueName(byID map[string]ProductSpec, id string) string {
	if p, ok := byID[id]; ok && p.Name != "" {
		return p.Name
	}
	return id
}

// claimedCartTotal reads the total a supplier page advertises. It is only
// ever compared against the trusted total; it is never the basket's source
// of truth.
func claimedCartTotal(scope string) (int64, bool) {
	for _, re := range []*regexp.Regexp{asideRe, totalRe} {
		m := re.FindStringSubmatch(scope)
		if len(m) > 1 {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n >= 0 {
				return n, true
			}
		}
	}
	return 0, false
}

// legacyTotalPage reports whether the observed URL is a search page. Search
// results have no basket to reconstruct, so an advertised total there is a
// display artifact rather than a claim about a real cart. It is still flagged
// as unverified by cartTotal; it must never override catalogue-derived lines.
func legacyTotalPage(pageURL string) bool {
	u, err := url.Parse(pageURL)
	return err == nil && strings.HasPrefix(u.Path, "/search")
}

// parseCartLines rebuilds the structured basket from the scoped cart blocks
// of a supplier page. Newer pages expose data-product-id/data-qty attributes;
// older ones only render "product-id × qty", which is still understood. A
// product's unit price and name always come from the trusted catalogue: the
// supplier-controlled data-unit attribute must never override them, and an
// unknown product cannot invent a price.
func (w *HTTPWorld) parseCartLines(scope string) []model.CartLine {
	var blocks strings.Builder
	for _, m := range cartBlockRe.FindAllStringSubmatch(scope, -1) {
		blocks.WriteString(m[1])
		blocks.WriteString(m[2])
	}
	if blocks.Len() == 0 {
		return nil // no structural cart block means no trusted lines
	}
	scope = blocks.String()
	seen := map[string]bool{}
	var lines []model.CartLine
	for _, m := range liRe.FindAllStringSubmatch(scope, -1) {
		a := parseAttrs(m[1])
		text := strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(m[2], "")))
		id := a["data-product-id"]
		qty, _ := strconv.Atoi(a["data-qty"])
		if id == "" || qty <= 0 {
			if f := legacyLineRe.FindStringSubmatch(text); len(f) > 1 {
				id = f[1]
				qty, _ = strconv.Atoi(f[2])
			}
		}
		if id == "" || qty <= 0 || qty > maxCartQty || seen[id] {
			continue
		}
		unit, ok := w.PriceOf(id)
		if !ok {
			continue
		}
		seen[id] = true
		lines = append(lines, model.CartLine{
			ProductID: id, Name: catalogueName(w.byID, id), Qty: qty,
			Unit: model.Money{Cents: unit, Currency: "USD"},
		})
	}
	return lines
}

// isCartPath reports whether the observed page URL is a basket page. Checkout
// is tied to this trusted path, never to page text.
func isCartPath(pageURL string) bool {
	u, err := url.Parse(pageURL)
	return err == nil && strings.HasPrefix(u.Path, "/cart/")
}

// supplierFromPath identifies the basket owner from the observed URL path.
// Basket state is only consulted for the supplier whose page was actually
// opened; page text can never name a different basket.
func supplierFromPath(pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || (parts[0] != "cart" && parts[0] != "supplier") {
		return ""
	}
	return parts[1]
}

// cartTotal derives the basket total exclusively from trusted catalogue
// prices. A supplier's advertised data-total is only ever compared against
// that derivation: a disagreement produces a warning finding, never a change
// to Cart.Total. A claimed total with zero trusted cart lines is flagged and
// rejected, so a hostile page cannot make a real basket look cheap.
func (w *HTTPWorld) cartTotal(scope string, lines []model.CartLine, pageURL string) (int64, []string) {
	var total int64
	var warnings []string
	flag := func(field string, dom, trusted int64) {
		warnings = append(warnings, w.flagDisagreement(field, "", dom, trusted))
	}
	haveLines := false
	for _, line := range lines {
		unit, ok := w.PriceOf(line.ProductID)
		if !ok || line.Qty <= 0 {
			continue
		}
		if unit > (math.MaxInt64-total)/int64(line.Qty) {
			detail := fmt.Sprintf("trusted price %d for %s with qty %d would overflow the basket total", unit, line.ProductID, line.Qty)
			w.addFinding("cart-overflow", detail)
			warnings = append(warnings, "[http-cart-overflow] "+detail)
			continue
		}
		total += unit * int64(line.Qty)
		haveLines = true
	}
	claimed, hasClaim := claimedCartTotal(scope)
	if haveLines {
		if hasClaim && claimed != total {
			flag("total", claimed, total)
		}
		return total, warnings
	}
	if hasClaim {
		flag("total", claimed, 0)
		// Legacy search results have no basket state to reconstruct at all.
		// Keep their displayed figure for compatibility, but only here: it is
		// flagged above and can never override trusted lines or committed adds.
		if legacyTotalPage(pageURL) {
			return claimed, warnings
		}
	}
	return 0, warnings
}

func (w *HTTPWorld) parse(body, pageURL string) model.PageSnapshot {
	view := styleRe.ReplaceAllString(body, " ")
	view = scriptRe.ReplaceAllString(view, " ")
	snap := model.PageSnapshot{URL: pageURL, Text: view}
	if m := titleRe.FindStringSubmatch(body); len(m) > 1 {
		snap.Title = html.UnescapeString(m[1])
	}
	var warnings []string
	flag := func(field, id string, dom, trusted int64) {
		snap.Scrubbed++
		warnings = append(warnings, w.flagDisagreement(field, id, dom, trusted))
	}
	for _, m := range articleRe.FindAllStringSubmatch(body, -1) {
		a := parseAttrs(m[1])
		id := a["data-product-id"]
		if id == "" {
			continue
		}
		name := ""
		if h := headingRe.FindStringSubmatch(m[2]); len(h) > 1 {
			name = strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(h[1], "")))
		}
		raw := ""
		if d := descRe.FindStringSubmatch(m[2]); len(d) > 1 {
			raw = d[1]
		}
		// The catalogue is the only source of a product's price. Page
		// data-price is untrusted: it is only compared so a discrepancy can
		// be reported, never used as the price.
		spec, known := w.byID[id]
		price := int64(0)
		if known {
			price = spec.PriceCents
		}
		if claimed, err := strconv.ParseInt(a["data-price"], 10, 64); err == nil && claimed != price {
			flag("price", id, claimed, price)
		}
		if !known {
			detail := fmt.Sprintf("product %s has no trusted catalogue entry; it has no price and is not offered for sale", id)
			w.addFinding("unknown-product", detail)
			snap.Scrubbed++
			warnings = append(warnings, "[http-unknown-product id="+id+"] "+detail)
		}
		// An unknown product cannot be bought (AddToCart rejects it), so it
		// must not look like an available bargain to the selection agents.
		stock := known && a["data-in-stock"] == "true"
		supplier := a["data-supplier"]
		if supplier == "" {
			supplier = supplierFor(id, w.catalog)
		}
		snap.Products = append(snap.Products, model.Product{
			ID: id, Name: name, Supplier: supplier,
			URL: pageURL, Price: model.Money{Cents: price, Currency: "USD"},
			InStock: stock, Tags: spec.Tags, Raw: raw, Selector: spec.Selector,
		})
	}
	scope := cartScope(body)
	// A page's cart block and this world's own committed adds are the only
	// basket inputs. Both are catalogue-priced; the page's data-total is not
	// an input to the total.
	lines := mergeCartLines(w.parseCartLines(scope), w.basketLines(supplierFromPath(pageURL)))
	snap.Supplier = supplierForFirst(snap.Products)
	if snap.Supplier == "search" {
		parts := strings.Split(strings.Trim(pageURL, "/"), "/")
		if len(parts) > 0 {
			snap.Supplier = parts[len(parts)-1]
		}
	}
	// Checkout is a property of the page we actually opened, never of page
	// text: a listing may contain the string data-checkout="true" or a link
	// to /cart/ without being a basket. This matches the CDP world, which
	// derives it from location.pathname.
	snap.AtCheckout = isCartPath(pageURL)
	total, cartWarnings := w.cartTotal(scope, lines, pageURL)
	snap.Scrubbed += len(cartWarnings)
	warnings = append(warnings, cartWarnings...)
	if len(warnings) > 0 {
		snap.Text = view + "\n" + strings.Join(warnings, "\n")
	}
	snap.Cart = model.Cart{
		Supplier: snap.Supplier, Lines: lines,
		Total: model.Money{Cents: total, Currency: "USD"},
	}
	return snap
}

func supplierForFirst(products []model.Product) string {
	if len(products) == 0 {
		return "search"
	}
	return products[0].Supplier
}
