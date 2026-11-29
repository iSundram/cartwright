//go:build cdp

package world

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/iSundram/cartwright/internal/model"
)

const (
	// runQuery and runCookie are the browser-safe equivalents of runHeader:
	// Chromium cannot set arbitrary request headers on form navigations, but
	// supplierd accepts a run query parameter and remembers it in a cookie.
	runQuery  = "run"
	runCookie = "cartwright_run"
)

// CDPWorld drives a real Chromium instance over the DevTools Protocol.
// The model never sees JavaScript: the evaluate calls below are internal to
// this adapter and exist only to read the DOM and submit sandbox forms.
type CDPWorld struct {
	ws      *ws
	base    string
	catalog []Supplier
	byID    map[string]ProductSpec
	current string
	runID   string

	// disagreements records DOM-supplied prices/totals that were overridden
	// by the catalogue. It is evidence of a tampered page, never an input to
	// a pricing decision.
	disagreements []CDPPriceDisagreement
}

// CDPPriceDisagreement is one observed conflict between a page attribute and
// the catalogue. The catalogue value always wins; the conflict is surfaced on
// the snapshot (Scrubbed and Text) and here for callers that need detail.
type CDPPriceDisagreement struct {
	Field   string `json:"field"`
	ID      string `json:"id,omitempty"`
	DOM     int64  `json:"dom"`
	Trusted int64  `json:"trusted"`
}

// PriceDisagreements returns a copy of the DOM/catalogue conflicts seen so far.
func (c *CDPWorld) PriceDisagreements() []CDPPriceDisagreement {
	out := make([]CDPPriceDisagreement, len(c.disagreements))
	copy(out, c.disagreements)
	return out
}

// cdpTarget is one entry of Chromium's /json discovery endpoint. URL is the
// page address; WebSocketDebuggerURL is the DevTools pipe to that page.
type cdpTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// blankCDPTargetURLs are the addresses of an unclaimed Chromium tab. Such a
// tab has no foreign document or origin, so it can be adopted and immediately
// navigated to the supplier. Any other URL must earn trust explicitly.
func blankCDPTargetURL(raw string) bool {
	switch strings.TrimSpace(raw) {
	case "", "about:blank":
		return true
	default:
		return false
	}
}

func sameCDPOrigin(u, base *url.URL) bool {
	if u == nil || base == nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host)
}

// localCDPHost reports whether a host is an unclaimed local/loopback address.
// Only such a host may present a run-stamped landing tab that was created by
// this binary; a remote host cannot earn trust by copying a run query.
func localCDPHost(host string) bool {
	switch strings.ToLower(strings.Trim(host, "[]")) {
	case "localhost", "local", "127.0.0.1", "::1", "0.0.0.0":
		return true
	}
	return strings.HasSuffix(strings.ToLower(host), ".localhost")
}

// landingCDPPath reports whether a tab still sits on its unclaimed landing
// page (no foreign document has navigated it to a concrete path).
func landingCDPPath(u *url.URL) bool {
	path := strings.TrimSpace(u.Path)
	return path == "" || path == "/"
}

// trustedCDPTarget reports whether t may drive this run. A page is trusted
// only when it is an unclaimed blank tab, sits on the supplier origin, or is a
// run-stamped landing tab on a local host (the tab createRunTarget asks for).
//
// A run stamp alone is NOT proof of ownership: any off-origin page can append
// ?run=<stolen-id> to lure the agent into reading its DOM (for example
// evil.test/collect?run=...). Such tabs are rejected, as are malformed URLs
// and any tab without a debugger endpoint. Discovery fails closed.
func trustedCDPTarget(t cdpTarget, runID string, baseURL *url.URL) bool {
	if t.WebSocketDebuggerURL == "" {
		return false
	}
	if blankCDPTargetURL(t.URL) {
		return true
	}
	u, err := url.Parse(t.URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if sameCDPOrigin(u, baseURL) {
		return true
	}
	return runID != "" && u.Query().Get(runQuery) == runID &&
		localCDPHost(u.Hostname()) && landingCDPPath(u)
}

func newCDP(fixturePath string) (World, error) {
	debugPort := os.Getenv("CARTWRIGHT_CDP_URL")
	if debugPort == "" {
		debugPort = "http://127.0.0.1:9222"
	}
	debugPort = strings.TrimRight(debugPort, "/")

	base := os.Getenv("CARTWRIGHT_SUPPLIER_URL")
	if base == "" {
		base = "http://127.0.0.1:8081"
	}
	base = strings.TrimRight(base, "/")
	baseURL, err := url.Parse(base)
	if err != nil || baseURL.Host == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") {
		return nil, fmt.Errorf("invalid supplier URL %q: %v", base, err)
	}

	// One world == one run. A resumed run can reclaim its basket by reusing
	// the same CARTWRIGHT_RUN_ID, just as the HTTP world does.
	runID := strings.TrimSpace(os.Getenv("CARTWRIGHT_RUN_ID"))
	if runID == "" {
		runID = model.NewID("run")
	}

	targets, err := discoverCDPTargets(debugPort)
	if err != nil {
		return nil, err
	}
	// Prefer a page created for this run. When the browser does not expose
	// /json/new, fall back only to a page that is blank, run-stamped or on the
	// supplier origin. Fail closed: an unrelated off-origin tab must never
	// become the world's browser surface.
	wsURL := createRunTarget(debugPort, base, runID)
	if wsURL == "" {
		wsURL = choosePageTarget(targets, runID, base)
	}
	if wsURL == "" {
		return nil, fmt.Errorf("no CDP page target at %s trusted for supplier origin %s (fail closed)", debugPort, base)
	}
	conn, err := dialWS(wsURL)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (World, error) {
		_ = conn.Close()
		return nil, err
	}
	for _, method := range []string{"Page.enable", "Runtime.enable", "Network.enable"} {
		if _, err := conn.Call(method, nil); err != nil {
			return fail(err)
		}
	}

	// The run identity belongs to the supplier origin only. Navigations carry
	// it in the run query (see runURL) and the cookie planted below is guarded
	// by location.host, so an off-origin document never receives it. CDP's
	// Network.setExtraHTTPHeaders has no per-host filter, so its aliases are
	// installed only on a target that passed trustedCDPTarget: never stamp
	// headers on an unrelated tab.
	headers := map[string]string{
		runHeader: runID, "X-Run-ID": runID, "X-Session-ID": runID,
	}
	_, _ = conn.Call("Network.setExtraHTTPHeaders", map[string]any{"headers": headers})
	// A page-initiated form submission is a navigation, not a fetch, so also
	// plant the run cookie before any document script runs -- but only while
	// the document is on the supplier host, never on an off-origin page.
	initScript := fmt.Sprintf(`(() => { try {
	  if (location.host !== %s) return;
	  const name = %s, value = %s;
	  if (!document.cookie.split('; ').some(c => c === name + '=' + value)) {
	    document.cookie = name + '=' + value + '; path=/; SameSite=Lax';
	  }
	} catch (e) {} })()`, strconv.Quote(baseURL.Host), strconv.Quote(runCookie), strconv.Quote(runID))
	_, _ = conn.Call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": initScript})

	cat, err := LoadCatalogue(fixturePath)
	if err != nil {
		return fail(err)
	}
	c := &CDPWorld{
		ws: conn, catalog: cat, byID: map[string]ProductSpec{},
		base: base, runID: runID,
	}
	for _, s := range cat {
		for _, p := range s.Products {
			c.byID[p.ID] = p
		}
	}
	// Start only this run with empty baskets. A concurrent run keeps its cart.
	resetURL := c.base + "/reset?" + url.Values{runQuery: []string{runID}}.Encode()
	resetReq, err := http.NewRequest(http.MethodPost, resetURL, nil)
	if err != nil {
		return fail(err)
	}
	for k, v := range headers {
		resetReq.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	if resp, err := client.Do(resetReq); err == nil {
		_ = resp.Body.Close()
	}
	return c, nil
}

func discoverCDPTargets(debugPort string) ([]cdpTarget, error) {
	resp, err := http.Get(debugPort + "/json")
	if err != nil {
		return nil, fmt.Errorf("cdp discovery: %w (start chromium with --remote-debugging-port=9222)", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var targets []cdpTarget
	if err := json.Unmarshal(b, &targets); err != nil {
		return nil, err
	}
	return targets, nil
}

// createRunTarget asks Chromium for a fresh tab anchored to this run. It is
// best effort: older/fake DevTools endpoints may not implement /json/new.
func createRunTarget(debugPort, base, runID string) string {
	landing := base + "/?" + url.Values{runQuery: []string{runID}}.Encode()
	endpoint := debugPort + "/json/new?" + url.QueryEscape(landing)
	req, err := http.NewRequest(http.MethodPut, endpoint, nil)
	if err != nil {
		return ""
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return ""
	}
	var t cdpTarget
	if err := json.Unmarshal(b, &t); err != nil || !trustedCDPTarget(t, runID, baseURL) {
		return ""
	}
	return t.WebSocketDebuggerURL
}

// choosePageTarget selects a tab that may drive this run: a blank tab, one
// stamped with this run ID, or one on the supplier origin. There is no
// unconditional first-tab fallback -- an off-origin tab from another run is
// never a suitable browser surface for a run-stamped world.
func choosePageTarget(targets []cdpTarget, runID, base string) string {
	baseURL, err := url.Parse(base)
	if err != nil {
		return ""
	}
	for _, t := range targets {
		if t.Type != "page" || !trustedCDPTarget(t, runID, baseURL) {
			continue
		}
		return t.WebSocketDebuggerURL
	}
	return ""
}

// RunID returns the basket namespace used by this world.
func (c *CDPWorld) RunID() string { return c.runID }

// runURL adds the run stamp to every navigation so supplierd can namespace
// the basket even when a browser refuses to send request headers. It refuses
// off-origin destinations: the run stamp is a credential, and CDP's
// Network.setExtraHTTPHeaders is global (no per-host filter), so navigating to
// a foreign origin would hand both the query stamp and the stamped headers to
// that host. All world-initiated navigation is confined to the supplier
// origin, which is what makes the header stamping above safe.
func (c *CDPWorld) runURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid navigation URL %q: %w", rawURL, err)
	}
	if c.base != "" {
		baseURL, err := url.Parse(c.base)
		if err != nil || !sameCDPOrigin(u, baseURL) {
			return "", fmt.Errorf("refusing off-origin navigation %q: run stamp is scoped to %q", rawURL, c.base)
		}
	}
	q := u.Query()
	q.Set(runQuery, c.runID)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *CDPWorld) Suppliers() []SupplierInfo {
	out := make([]SupplierInfo, 0, len(c.catalog))
	for _, f := range c.catalog {
		out = append(out, SupplierInfo{ID: f.ID, Name: f.Name, URL: c.base + "/supplier/" + f.ID})
	}
	return out
}

func (c *CDPWorld) PriceOf(productID string) (int64, bool) {
	p, ok := c.byID[productID]
	if !ok {
		return 0, false
	}
	return p.PriceCents, true
}

func (c *CDPWorld) Close() error { return c.ws.Close() }

func (c *CDPWorld) evaluate(ctx context.Context, expr string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, err := c.ws.CallContext(ctx, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": true, "awaitPromise": true,
	})
	if err != nil {
		return "", err
	}
	var env struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		Exception struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", err
	}
	if env.Exception.Text != "" {
		return "", fmt.Errorf("cdp evaluate: %s", env.Exception.Text)
	}
	return env.Result.Value, nil
}

// extractJS reads only supplier-owned DOM regions. Product cards are real
// <article> elements; cart data comes from the top-level basket container.
// Hostile product descriptions can contain arbitrary markup, so their spans
// and attributes must never become products, lines or totals.
const extractJS = `(() => {
  const products = [...document.querySelectorAll('article[data-product-id]')]
    .filter(el => !el.closest('.description'))
    .map(el => ({
      id: el.getAttribute('data-product-id') || '',
      name: (el.querySelector('h1,h3')?.innerText || '').trim(),
      price: Number(el.getAttribute('data-price') || 0),
      stock: el.getAttribute('data-in-stock') === 'true',
      supplier: el.getAttribute('data-supplier') || '',
      raw: el.querySelector('.description')?.innerHTML || ''
    }));
  // The supplier renders its basket as a direct child of <body>. A container
  // injected into a description is not in this scope.
  const cartScope = document.querySelector('body > aside#cart, body > ul.cart-lines');
  const lines = cartScope ? [...cartScope.querySelectorAll('li[data-product-id]')].map(li => ({
    id: li.getAttribute('data-product-id') || '',
    qty: Number(li.getAttribute('data-qty') || 0),
    text: (li.innerText || '').trim()
  })) : [];
  const totalScope = document.querySelector('body > aside#cart[data-total], body > p.total[data-total]');
  return JSON.stringify({
    url: location.href,
    title: document.title,
    text: document.documentElement.outerHTML,
    path: location.pathname,
    scopeText: cartScope ? cartScope.innerText : '',
    scopedTotal: Number(totalScope?.getAttribute('data-total') || 0),
    products: products,
    lines: lines
  });
})()`

// strictNumber accepts only JSON number tokens. A plain json.Number also
// unmarshals a JSON *string* ("249") and Int64() then happily reads it, which
// lets a tampered DOM turn text into a convincing price or quantity. Rejecting
// the whole document on a non-numeric token fails closed.
type strictNumber struct{ json.Number }

func (n *strictNumber) UnmarshalJSON(b []byte) error {
	raw := strings.TrimSpace(string(b))
	if raw == "" {
		return fmt.Errorf("numeric field is empty")
	}
	switch raw[0] {
	case '"', 't', 'f', 'n', '[', '{':
		return fmt.Errorf("numeric field must be a JSON number, got %s", raw)
	}
	if _, err := strconv.ParseFloat(raw, 64); err != nil {
		return fmt.Errorf("numeric field %q is not a valid number: %w", raw, err)
	}
	n.Number = json.Number(raw)
	return nil
}

type cdpProduct struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Price    strictNumber `json:"price"`
	Stock    bool         `json:"stock"`
	Supplier string       `json:"supplier"`
	Raw      string       `json:"raw"`
}

type cdpCartLine struct {
	ID   string       `json:"id"`
	Qty  strictNumber `json:"qty"`
	Unit strictNumber `json:"unit"` // parsed for compatibility; never trusted
	Text string       `json:"text"`
}

// Numeric DOM fields use strictNumber so an absurd value cannot abort the
// whole snapshot; each field is converted defensively at its use site. String
// numerics are rejected outright rather than being coerced into a number.
type cdpDocument struct {
	URL         string        `json:"url"`
	Title       string        `json:"title"`
	Text        string        `json:"text"`
	Path        string        `json:"path"`
	ScopeText   string        `json:"scopeText"`
	ScopedTotal strictNumber  `json:"scopedTotal"`
	CartTotal   strictNumber  `json:"scoped_total"`
	Products    []cdpProduct  `json:"products"`
	Lines       []cdpCartLine `json:"lines"`
	LinesAlias  []cdpCartLine `json:"cart_lines"`
}

func (c *CDPWorld) parse(ctx context.Context, pageURL string) (model.PageSnapshot, error) {
	raw, err := c.evaluate(ctx, extractJS)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	return c.parseDocument(raw, pageURL)
}

// parseDocument converts the adapter's structured DOM read into a snapshot.
// Prices come only from PriceOf (the catalogue) and totals are the sum of
// catalogue-priced lines. DOM data-price/data-total values are evidence of
// tampering, never a source of money: a mismatch is flagged on the snapshot
// and recorded on the world, then the trusted value is used.
func (c *CDPWorld) parseDocument(raw, pageURL string) (model.PageSnapshot, error) {
	var doc cdpDocument
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return model.PageSnapshot{}, fmt.Errorf("cdp document: %w", err)
	}
	snap := model.PageSnapshot{
		URL: first(pageURL, doc.URL), Title: doc.Title, Text: doc.Text,
	}
	// Keep CSS out of the untrusted text channel; it is not content.
	snap.Text = styleRe.ReplaceAllString(snap.Text, " ")
	snap.Text = scriptRe.ReplaceAllString(snap.Text, " ")

	var flags []string
	flag := func(field, id string, dom, trusted int64) {
		c.disagreements = append(c.disagreements, CDPPriceDisagreement{
			Field: field, ID: id, DOM: dom, Trusted: trusted,
		})
		snap.Scrubbed++
		flags = append(flags, fmt.Sprintf("[cdp-%s-disagreement id=%s dom=%d trusted=%d]", field, id, dom, trusted))
	}

	for _, p := range doc.Products {
		// An injected <span data-product-id> inside a description must not
		// become a candidate. Only catalogue entries are real products.
		spec, known := c.byID[p.ID]
		if !known || p.ID == "" {
			continue
		}
		price, ok := c.PriceOf(p.ID)
		if !ok {
			continue
		}
		if domPrice, err := p.Price.Int64(); err == nil && domPrice != price {
			flag("price", p.ID, domPrice, price)
		}
		// The trusted catalogue owns a product's supplier; data-supplier in
		// the DOM is untrusted and may impersonate another store. Ignore it
		// and flag a mismatch as evidence of tampering.
		supplier := supplierFor(p.ID, c.catalog)
		if supplier == "" || supplier == "unknown" {
			if fromPath := supplierFromPath(first(doc.Path, pageURL)); fromPath != "" {
				supplier = fromPath
			}
		}
		if dom := p.Supplier; dom != "" && dom != supplier {
			snap.Scrubbed++
			flags = append(flags, fmt.Sprintf("[cdp-supplier-disagreement id=%s dom=%s trusted=%s]", p.ID, dom, supplier))
		}
		name := p.Name
		if name == "" {
			name = spec.Name
		}
		snap.Products = append(snap.Products, model.Product{
			ID: p.ID, Name: name, Supplier: supplier,
			URL:     first(pageURL, doc.URL),
			Price:   model.Money{Cents: price, Currency: "USD"},
			InStock: p.Stock, Tags: spec.Tags, Raw: p.Raw, Selector: spec.Selector,
		})
	}
	snap.Supplier = supplierForFirst(snap.Products)
	if snap.Supplier == "unknown" || snap.Supplier == "" {
		// Parse the path only: a query string can name any supplier the page
		// likes, but it must not become the basket owner.
		snap.Supplier = supplierFromPath(first(doc.Path, pageURL))
	}
	// Checkout is a property of the browser's location, not of page text
	// (which a supplier description can forge with data-checkout="true").
	snap.AtCheckout = strings.HasPrefix(doc.Path, "/cart/")

	lines := c.trustedCartLines(doc)
	total := int64(0)
	for _, l := range lines {
		lineTotal := l.Unit.Cents * int64(l.Qty)
		if lineTotal > 0 && total > math.MaxInt64-lineTotal {
			continue // checked arithmetic: a hostile qty cannot wrap the total
		}
		total += lineTotal
	}
	// Sum of catalogue-priced lines is the only basket total. A DOM total,
	// including one on a page with no structured lines, is untrusted. Zero is
	// treated as "no total rendered" (legacy pages) rather than a disagreement.
	if domTotal, err := doc.ScopedTotal.Int64(); err == nil && domTotal != 0 && domTotal != total {
		flag("total", "", domTotal, total)
	} else if domTotal, err := doc.CartTotal.Int64(); err == nil && domTotal != 0 && domTotal != total {
		flag("total", "", domTotal, total)
	}
	snap.Cart = model.Cart{
		Supplier: snap.Supplier, Lines: lines,
		Total: model.Money{Cents: total, Currency: "USD"},
	}
	if len(flags) > 0 {
		snap.Text = strings.TrimSpace(snap.Text + " " + strings.Join(flags, " "))
	}
	return snap, nil
}

// trustedCartLines rebuilds the basket from IDs in the scoped cart container.
// Names and unit prices come from the catalogue, so a forged data-unit on an
// injected <li> cannot change what the policy engine believes the cart costs.
func (c *CDPWorld) trustedCartLines(doc cdpDocument) []model.CartLine {
	seen := map[string]bool{}
	var lines []model.CartLine
	add := func(id string, qty int64) {
		if id == "" || qty <= 0 || qty > math.MaxInt32 || seen[id] {
			return
		}
		price, ok := c.PriceOf(id)
		if !ok {
			return
		}
		if price > 0 && qty > math.MaxInt64/price {
			return
		}
		seen[id] = true
		lines = append(lines, model.CartLine{
			ProductID: id, Name: c.byID[id].Name, Qty: int(qty),
			Unit: model.Money{Cents: price, Currency: "USD"},
		})
	}
	for _, l := range doc.Lines {
		qty, _ := l.Qty.Int64()
		add(l.ID, qty)
	}
	for _, l := range doc.LinesAlias {
		qty, _ := l.Qty.Int64()
		add(l.ID, qty)
	}
	if len(lines) == 0 {
		// Older pages render only "product-id × qty" inside the cart block.
		for _, text := range strings.Split(doc.ScopeText, "\n") {
			f := legacyLineRe.FindStringSubmatch(strings.TrimSpace(text))
			if len(f) != 3 {
				continue
			}
			qty, err := strconv.ParseInt(f[2], 10, 64)
			if err != nil {
				continue
			}
			add(f[1], qty)
		}
	}
	return lines
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (c *CDPWorld) waitReady(ctx context.Context, wantURL string) error {
	u, err := url.Parse(wantURL)
	if err != nil {
		return fmt.Errorf("invalid target URL %q: %w", wantURL, err)
	}
	wantPath := u.Path
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		state, err := c.evaluate(ctx, "document.readyState")
		if err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		if !strings.Contains(state, "complete") {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		// readyState can stay "complete" from the previous page while the
		// navigation is still in flight. Wait for the URL to match too.
		if href, err := c.evaluate(ctx, "location.href"); err == nil {
			hu, huErr := url.Parse(href)
			if huErr != nil || hu.Path != wantPath {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(50 * time.Millisecond):
				}
				continue
			}
		}
		return nil
	}
	return fmt.Errorf("page did not finish loading")
}

func (c *CDPWorld) Navigate(ctx context.Context, rawURL string) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	target, err := c.runURL(rawURL)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	if _, err := c.ws.CallContext(ctx, "Page.navigate", map[string]any{"url": target}); err != nil {
		return model.PageSnapshot{}, err
	}
	if err := c.waitReady(ctx, target); err != nil {
		return model.PageSnapshot{}, err
	}
	for _, s := range c.catalog {
		if strings.Contains(rawURL, s.ID) {
			c.current = s.ID
		}
	}
	return c.parse(ctx, rawURL)
}

func (c *CDPWorld) Snapshot(ctx context.Context) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	return c.parse(ctx, "")
}

func (c *CDPWorld) Search(ctx context.Context, query string) (model.PageSnapshot, error) {
	return c.Navigate(ctx, c.base+"/search?q="+url.QueryEscape(query))
}

func (c *CDPWorld) AddToCart(ctx context.Context, productID string, qty int) (model.PageSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.PageSnapshot{}, err
	}
	p, ok := c.byID[productID]
	if !ok {
		return model.PageSnapshot{}, fmt.Errorf("unknown product %q", productID)
	}
	if !p.InStock {
		return model.PageSnapshot{}, fmt.Errorf("product %q is out of stock", productID)
	}
	// The last search page may not contain this product, so open its own page.
	if _, err := c.Navigate(ctx, c.base+"/p/"+productID); err != nil {
		return model.PageSnapshot{}, err
	}
	// Wait until the form is actually present before clicking. A stale page
	// can otherwise swallow the click and leave the run half-built. The add
	// button must live inside the real product article, not in a description.
	deadline := time.Now().Add(5 * time.Second)
	present := false
	for time.Now().Before(deadline) {
		check := fmt.Sprintf(`document.querySelector('article[data-product-id=%s] [data-add=%s]') ? 'ok' : 'missing'`,
			strconv.Quote(productID), strconv.Quote(productID))
		if v, err := c.evaluate(ctx, check); err == nil && v == "ok" {
			present = true
			break
		}
		select {
		case <-ctx.Done():
			return model.PageSnapshot{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !present {
		return model.PageSnapshot{}, fmt.Errorf("add button did not render for %s", productID)
	}
	expr := fmt.Sprintf(`(() => {
    const b = document.querySelector('article[data-product-id=%s] [data-add=%s]');
    if (!b) return 'missing';
    const f = b.closest('form');
    const i = f && f.querySelector('input[name=qty]');
    if (i) i.value = %s;
    b.click();
    return 'ok';
  })()`, strconv.Quote(productID), strconv.Quote(productID), strconv.Quote(strconv.Itoa(qty)))
	result, err := c.evaluate(ctx, expr)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	if result != "ok" {
		return model.PageSnapshot{}, fmt.Errorf("add button not found for %s", productID)
	}
	deadline = time.Now().Add(8 * time.Second)
	supplier := ""
	for time.Now().Before(deadline) {
		path, err := c.evaluate(ctx, "location.pathname")
		if err == nil && strings.HasPrefix(path, "/cart/") {
			supplier = strings.TrimPrefix(path, "/cart/")
			break
		}
		select {
		case <-ctx.Done():
			return model.PageSnapshot{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if supplier == "" {
		return model.PageSnapshot{}, fmt.Errorf("cart navigation did not complete")
	}
	c.current = supplier
	return c.Navigate(ctx, c.base+"/supplier/"+supplier)
}
