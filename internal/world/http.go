package world

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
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

type HTTPWorld struct {
	base    string
	client  *http.Client
	catalog []Supplier
	byID    map[string]ProductSpec
	mu      sync.Mutex // guards current
	current string
	runID   string
	breaker *resilience.Breaker
	retry   resilience.Retry
}

// runTransport stamps every request (GET, POST /add, POST /reset) with the
// world's run ID. Cloning the request avoids mutating a caller-owned header.
type runTransport struct {
	runID string
	base  http.RoundTripper
}

func (t runTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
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
	if _, err := url.Parse(base); err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	runID := strings.TrimSpace(os.Getenv("CARTWRIGHT_RUN_ID"))
	if runID == "" {
		runID = model.NewID("run")
	}
	w := &HTTPWorld{
		base: base, catalog: cat, byID: map[string]ProductSpec{}, runID: runID,
		client: &http.Client{
			Timeout: 10 * time.Second, Jar: jar,
			Transport: runTransport{runID: runID, base: http.DefaultTransport},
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
	b, err := io.ReadAll(resp.Body)
	return b, resp.Header, err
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
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusSeeOther {
		return model.PageSnapshot{}, fmt.Errorf("add returned %d", resp.StatusCode)
	}
	supplier := resp.Header.Get("X-Cart-Updated")
	if supplier == "" {
		return model.PageSnapshot{}, fmt.Errorf("no supplier in add response")
	}
	w.setCurrent(supplier)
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
	// basket page's <ul class="cart-lines">. Prefer those scopes so a hostile
	// product description containing <li> tags cannot forge cart contents.
	cartBlockRe  = regexp.MustCompile(`(?s)(?:<aside\b[^>]*id="cart"[^>]*>(.*?)</aside>|<ul\b[^>]*class="cart-lines"[^>]*>(.*?)</ul>)`)
	legacyLineRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.:-]*)\s*×\s*([0-9]+)$`)
)

func parseAttrs(s string) map[string]string {
	out := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(s, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// parseCartLines rebuilds the structured basket from supplier HTML. Newer
// pages expose data-product-id/data-qty/data-unit attributes; older ones only
// render "product-id × qty", which is still understood. Names and fallback
// unit prices come from the trusted catalogue, as in the simulator.
func (w *HTTPWorld) parseCartLines(body string) []model.CartLine {
	scope := body
	var blocks strings.Builder
	for _, m := range cartBlockRe.FindAllStringSubmatch(body, -1) {
		blocks.WriteString(m[1])
		blocks.WriteString(m[2])
	}
	if blocks.Len() > 0 {
		scope = blocks.String()
	}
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
		if id == "" || qty <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		unit, err := strconv.ParseInt(a["data-unit"], 10, 64)
		if err != nil || unit < 0 {
			if p, ok := w.byID[id]; ok {
				unit = p.PriceCents
			}
		}
		name := ""
		if p, ok := w.byID[id]; ok {
			name = p.Name
		}
		if name == "" {
			name = id
		}
		lines = append(lines, model.CartLine{
			ProductID: id, Name: name, Qty: qty,
			Unit: model.Money{Cents: unit, Currency: "USD"},
		})
	}
	return lines
}

func (w *HTTPWorld) parse(body, pageURL string) model.PageSnapshot {
	view := styleRe.ReplaceAllString(body, " ")
	view = scriptRe.ReplaceAllString(view, " ")
	snap := model.PageSnapshot{URL: pageURL, Text: view}
	if m := titleRe.FindStringSubmatch(body); len(m) > 1 {
		snap.Title = html.UnescapeString(m[1])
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
		price, _ := strconv.ParseInt(a["data-price"], 10, 64)
		stock := a["data-in-stock"] == "true"
		supplier := a["data-supplier"]
		if supplier == "" {
			supplier = supplierFor(id, w.catalog)
		}
		spec := w.byID[id]
		snap.Products = append(snap.Products, model.Product{
			ID: id, Name: name, Supplier: supplier,
			URL: pageURL, Price: model.Money{Cents: price, Currency: "USD"},
			InStock: stock, Tags: spec.Tags, Raw: raw, Selector: spec.Selector,
		})
	}
	total := int64(0)
	if m := totalRe.FindStringSubmatch(body); len(m) > 1 {
		total, _ = strconv.ParseInt(m[1], 10, 64)
	} else if m := asideRe.FindStringSubmatch(body); len(m) > 1 {
		total, _ = strconv.ParseInt(m[1], 10, 64)
	}
	snap.Supplier = supplierForFirst(snap.Products)
	if snap.Supplier == "search" {
		parts := strings.Split(strings.Trim(pageURL, "/"), "/")
		if len(parts) > 0 {
			snap.Supplier = parts[len(parts)-1]
		}
	}
	snap.AtCheckout = strings.Contains(pageURL, "/cart/") || strings.Contains(body, `data-checkout="true"`)
	snap.Cart = model.Cart{
		Supplier: snap.Supplier, Lines: w.parseCartLines(body),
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
