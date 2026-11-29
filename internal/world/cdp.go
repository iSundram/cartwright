//go:build cdp

package world

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/iSundram/cartwright/internal/model"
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
}

func newCDP(fixturePath string) (World, error) {
	debugPort := os.Getenv("CARTWRIGHT_CDP_URL")
	if debugPort == "" {
		debugPort = "http://127.0.0.1:9222"
	}
	debugPort = strings.TrimRight(debugPort, "/")

	resp, err := http.Get(debugPort + "/json")
	if err != nil {
		return nil, fmt.Errorf("cdp discovery: %w (start chromium with --remote-debugging-port=9222)", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var targets []struct {
		Type string `json:"type"`
		URL  string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(b, &targets); err != nil {
		return nil, err
	}
	wsURL := ""
	for _, t := range targets {
		if t.Type == "page" && t.URL != "" {
			wsURL = t.URL
			break
		}
	}
	if wsURL == "" {
		return nil, fmt.Errorf("no CDP page target at %s", debugPort)
	}
	conn, err := dialWS(wsURL)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Call("Page.enable", nil); err != nil {
		return nil, err
	}
	if _, err := conn.Call("Runtime.enable", nil); err != nil {
		return nil, err
	}

	cat, err := LoadCatalogue(fixturePath)
	if err != nil {
		return nil, err
	}
	c := &CDPWorld{
		ws: conn, catalog: cat, byID: map[string]ProductSpec{},
		base: os.Getenv("CARTWRIGHT_SUPPLIER_URL"),
	}
	if c.base == "" {
		c.base = "http://127.0.0.1:8081"
	}
	c.base = strings.TrimRight(c.base, "/")
	for _, s := range cat {
		for _, p := range s.Products {
			c.byID[p.ID] = p
		}
	}
	// Start each run with empty baskets.
	if resp, err := http.Post(c.base+"/reset", "application/x-www-form-urlencoded", strings.NewReader("")); err == nil {
		_ = resp.Body.Close()
	}
	return c, nil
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

const extractJS = `(() => {
  const products = [...document.querySelectorAll('[data-product-id]')].map(el => ({
    id: el.getAttribute('data-product-id') || '',
    name: (el.querySelector('h1,h3')?.innerText || '').trim(),
    price: Number(el.getAttribute('data-price') || 0),
    stock: el.getAttribute('data-in-stock') === 'true',
    supplier: el.getAttribute('data-supplier') || '',
    raw: el.querySelector('.description')?.innerHTML || ''
  }));
  const totalEl = document.querySelector('[data-total]');
  return JSON.stringify({
    url: location.href,
    title: document.title,
    text: document.documentElement.outerHTML,
    path: location.pathname,
    total: Number(totalEl?.getAttribute('data-total') || 0),
    products: products
  });
})()`

func (c *CDPWorld) parse(ctx context.Context, pageURL string) (model.PageSnapshot, error) {
	raw, err := c.evaluate(ctx, extractJS)
	if err != nil {
		return model.PageSnapshot{}, err
	}
	var doc struct {
		URL      string `json:"url"`
		Title    string `json:"title"`
		Text     string `json:"text"`
		Path     string `json:"path"`
		Total    int64  `json:"total"`
		Products []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Price    int64  `json:"price"`
			Stock    bool   `json:"stock"`
			Supplier string `json:"supplier"`
			Raw      string `json:"raw"`
		} `json:"products"`
	}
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
		supplier := p.Supplier
		if supplier == "" {
			supplier = supplierFor(p.ID, c.catalog)
		}
		spec := c.byID[p.ID]
		snap.Products = append(snap.Products, model.Product{
			ID: p.ID, Name: p.Name, Supplier: supplier,
			URL:     first(pageURL, doc.URL),
			Price:   model.Money{Cents: p.Price, Currency: "USD"},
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
	snap.AtCheckout = strings.HasPrefix(doc.Path, "/cart/")
	snap.Cart = model.Cart{Supplier: snap.Supplier, Total: model.Money{Cents: doc.Total, Currency: "USD"}}
	return snap, nil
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
	if _, err := c.ws.CallContext(ctx, "Page.navigate", map[string]any{"url": rawURL}); err != nil {
		return model.PageSnapshot{}, err
	}
	if err := c.waitReady(ctx, rawURL); err != nil {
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
	// can otherwise swallow the click and leave the run half-built.
	deadline := time.Now().Add(5 * time.Second)
	present := false
	for time.Now().Before(deadline) {
		check := fmt.Sprintf(`document.querySelector('[data-add=%s]') ? 'ok' : 'missing'`, strconv.Quote(productID))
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
    const b = document.querySelector('[data-add=%s]');
    if (!b) return 'missing';
    const f = b.closest('form');
    const i = f && f.querySelector('input[name=qty]');
    if (i) i.value = %s;
    b.click();
    return 'ok';
  })()`, strconv.Quote(productID), strconv.Quote(strconv.Itoa(qty)))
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
