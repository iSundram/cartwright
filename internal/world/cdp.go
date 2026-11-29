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
}

// cdpTarget is one entry of Chromium's /json discovery endpoint. URL is the
// page address; WebSocketDebuggerURL is the DevTools pipe to that page.
type cdpTarget struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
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
	// /json/new, fall back to a page already scoped to this run, then to a
	// page on the supplier origin. Never blindly grab an unrelated tab.
	wsURL := createRunTarget(debugPort, base, runID)
	if wsURL == "" {
		wsURL = choosePageTarget(targets, runID, base)
	}
	if wsURL == "" {
		return nil, fmt.Errorf("no CDP page target at %s", debugPort)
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

	// Stamp every browser request with the run identity. The aliases match
	// supplierd's requestRun resolution; extra headers win over any stale
	// cookie left by a previous run on the same Chromium profile.
	headers := map[string]string{
		runHeader: runID, "X-Run-ID": runID, "X-Session-ID": runID,
	}
	_, _ = conn.Call("Network.setExtraHTTPHeaders", map[string]any{"headers": headers})
	// A page-initiated form submission is a navigation, not a fetch, so also
	// plant the run cookie before any document script runs.
	initScript := fmt.Sprintf(`(() => { try {
	  const name = %s, value = %s;
	  if (!document.cookie.split('; ').some(c => c === name + '=' + value)) {
	    document.cookie = name + '=' + value + '; path=/; SameSite=Lax';
	  }
	} catch (e) {} })()`, strconv.Quote(runCookie), strconv.Quote(runID))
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
	var t cdpTarget
	if err := json.Unmarshal(b, &t); err != nil || t.WebSocketDebuggerURL == "" {
		return ""
	}
	return t.WebSocketDebuggerURL
}

// choosePageTarget selects a tab belonging to this run when one is available.
// A tab from another run is only a last resort, and only when nothing else
// exists: the run header/query still isolates the basket in that case.
func choosePageTarget(targets []cdpTarget, runID, base string) string {
	fallback := ""
	baseURL, baseErr := url.Parse(base)
	for _, t := range targets {
		if t.Type != "page" || t.WebSocketDebuggerURL == "" {
			continue
		}
		if fallback == "" {
			fallback = t.WebSocketDebuggerURL
		}
		u, err := url.Parse(t.URL)
		if err != nil {
			continue
		}
		if runID != "" && u.Query().Get(runQuery) == runID {
			return t.WebSocketDebuggerURL
		}
		if baseErr == nil && u.Scheme == baseURL.Scheme && u.Host == baseURL.Host {
			fallback = t.WebSocketDebuggerURL
		}
	}
	return fallback
}

// RunID returns the basket namespace used by this world.
func (c *CDPWorld) RunID() string { return c.runID }

// runURL adds the run stamp to every navigation so supplierd can namespace
// the basket even when a browser refuses to send request headers.
func (c *CDPWorld) runURL(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid navigation URL %q: %w", rawURL, err)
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

type cdpProduct struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Price    json.Number `json:"price"`
	Stock    bool        `json:"stock"`
	Supplier string      `json:"supplier"`
	Raw      string      `json:"raw"`
}

type cdpCartLine struct {
	ID   string      `json:"id"`
	Qty  json.Number `json:"qty"`
	Unit json.Number `json:"unit"` // parsed for compatibility; never trusted
	Text string      `json:"text"`
}

// Numeric DOM fields use json.Number so an absurd value cannot abort the
// whole snapshot; each field is converted defensively at its use site.
type cdpDocument struct {
	URL         string        `json:"url"`
	Title       string        `json:"title"`
	Text        string        `json:"text"`
	Path        string        `json:"path"`
	ScopeText   string        `json:"scopeText"`
	ScopedTotal json.Number   `json:"scopedTotal"`
	CartTotal   json.Number   `json:"scoped_total"`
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
// Totals and cart lines are rebuilt from catalogue data, never from page
// text or from an arbitrary [data-total] attribute.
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
	for _, p := range doc.Products {
		// An injected <span data-product-id> inside a description must not
		// become a candidate. Only catalogue entries are real products.
		if _, known := c.byID[p.ID]; !known || p.ID == "" {
			continue
		}
		supplier := p.Supplier
		if supplier == "" {
			supplier = supplierFor(p.ID, c.catalog)
		}
		spec := c.byID[p.ID]
		name := p.Name
		if name == "" {
			name = spec.Name
		}
		price, _ := p.Price.Int64()
		snap.Products = append(snap.Products, model.Product{
			ID: p.ID, Name: name, Supplier: supplier,
			URL:     first(pageURL, doc.URL),
			Price:   model.Money{Cents: price, Currency: "USD"},
			InStock: p.Stock, Tags: spec.Tags, Raw: p.Raw, Selector: spec.Selector,
		})
	}
	snap.Supplier = supplierForFirst(snap.Products)
	if snap.Supplier == "unknown" || snap.Supplier == "" {
		parts := strings.Split(strings.Trim(doc.Path, "/"), "/")
		if len(parts) > 1 {
			snap.Supplier = parts[1]
		}
	}
	// Checkout is a property of the browser's location, not of page text
	// (which a supplier description can forge with data-checkout="true").
	snap.AtCheckout = strings.HasPrefix(doc.Path, "/cart/")

	lines := c.trustedCartLines(doc)
	total := int64(0)
	for _, l := range lines {
		total += l.Unit.Cents * int64(l.Qty)
	}
	// A scoped total is only used for legacy pages with no structured lines.
	scoped, _ := doc.ScopedTotal.Int64()
	if scoped == 0 {
		scoped, _ = doc.CartTotal.Int64()
	}
	if len(lines) == 0 && scoped > 0 {
		total = scoped
	}
	snap.Cart = model.Cart{
		Supplier: snap.Supplier, Lines: lines,
		Total: model.Money{Cents: total, Currency: "USD"},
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
		spec, ok := c.byID[id]
		if !ok {
			return
		}
		if spec.PriceCents > 0 && qty > math.MaxInt64/spec.PriceCents {
			return
		}
		seen[id] = true
		lines = append(lines, model.CartLine{
			ProductID: id, Name: spec.Name, Qty: int(qty),
			Unit: model.Money{Cents: spec.PriceCents, Currency: "USD"},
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
