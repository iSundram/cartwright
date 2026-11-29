package world

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

type fakeSupplier struct {
	mu             sync.Mutex
	cart           map[string]map[string]int
	searchCalls    int
	searchCookies  []string
	addCookies     []string
	cartCalls      int
	addCalls       int
	addForm        map[string]string
	failSearches   int
	addStatus      int
	omitCartHeader bool
	loginUser      string
	loginPass      string
}

func newFakeSupplier(t *testing.T) (*fakeSupplier, *httptest.Server) {
	t.Helper()
	f := &fakeSupplier{cart: map[string]map[string]int{}}
	cat, err := LoadCatalogue("")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ProductSpec{}
	for _, s := range cat {
		for _, p := range s.Products {
			byID[p.ID] = p
		}
	}
	article := func(p ProductSpec, supplier string) string {
		return fmt.Sprintf(`<article id="%s" data-product-id="%s" data-price="%d" data-in-stock="%t" data-supplier="%s">
<h3>%s</h3><p class="price">%d.%02d USD</p><div class="description">%s</div>
<form action="/add" method="post"><input name="id" value="%s"><input name="qty" value="1"></form></article>`,
			p.Selector, p.ID, p.PriceCents, p.InStock, supplier, p.Name,
			p.PriceCents/100, p.PriceCents%100, p.Raw, p.ID)
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("X-Cartwright-Untrusted", "true")
		path := strings.Trim(r.URL.Path, "/")
		switch {
		case path == "reset":
			f.cart = map[string]map[string]int{}
			w.WriteHeader(200)
		case path == "login":
			f.loginUser, f.loginPass = r.URL.Query().Get("user"), r.URL.Query().Get("pass")
			http.SetCookie(w, &http.Cookie{Name: "cartwright_session", Value: "demo", Path: "/"})
			fmt.Fprintln(w, "login ok")
		case path == "search":
			f.searchCalls++
			f.searchCookies = append(f.searchCookies, r.Header.Get("Cookie"))
			if f.failSearches > 0 {
				f.failSearches--
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
			var b strings.Builder
			b.WriteString(`<html><head><style>body{color:red}</style><title>Search &amp; results</title><script>alert(1)</script></head><body><h1>Search</h1>`)
			for _, s := range cat {
				for _, p := range s.Products {
					if q != "" && !strings.Contains(strings.ToLower(p.Name), q) && !hasTagF(p.Tags, q) {
						continue
					}
					b.WriteString(article(p, s.ID))
				}
			}
			b.WriteString(`<aside id="cart" data-total="0"></aside></body></html>`)
			_, _ = w.Write([]byte(b.String()))
		case strings.HasPrefix(path, "supplier/"):
			id := strings.TrimPrefix(path, "supplier/")
			var sup *Supplier
			for i := range cat {
				if cat[i].ID == id {
					sup = &cat[i]
				}
			}
			if sup == nil {
				http.NotFound(w, r)
				return
			}
			var b strings.Builder
			fmt.Fprintf(&b, `<html><head><title>%s &amp; co</title></head><body>`, sup.Name)
			for _, p := range sup.Products {
				b.WriteString(article(p, sup.ID))
			}
			_, total := f.totals(id)
			fmt.Fprintf(&b, `<aside id="cart" data-total="%d"></aside></body></html>`, total)
			_, _ = w.Write([]byte(b.String()))
		case strings.HasPrefix(path, "p/"):
			p, ok := byID[strings.TrimPrefix(path, "p/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			// Detail pages omit data-supplier: parse must fall back to the catalogue.
			_, _ = w.Write([]byte("<html><body>" + article(p, "") + "</body></html>"))
		case path == "cart/freshmart" || path == "cart/greenbox" || path == "cart/pantrydirect":
			f.cartCalls++
			id := strings.TrimPrefix(path, "cart/")
			_, total := f.totals(id)
			fmt.Fprintf(w, `<html><head><title>Basket</title></head><body><h1>Basket %s</h1><p class="total" data-total="%d"></p></body></html>`, id, total)
		case path == "add":
			f.addCookies = append(f.addCookies, r.Header.Get("Cookie"))
			f.addCalls++
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", 400)
				return
			}
			f.addForm = map[string]string{"id": r.Form.Get("id"), "qty": r.Form.Get("qty")}
			if f.addStatus != 0 {
				w.WriteHeader(f.addStatus)
				return
			}
			id, qty := r.Form.Get("id"), r.Form.Get("qty")
			p, ok := byID[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			if !p.InStock || qty == "0" {
				http.Error(w, "unavailable", http.StatusConflict)
				return
			}
			sup := ""
			for _, s := range cat {
				for _, sp := range s.Products {
					if sp.ID == id {
						sup = s.ID
					}
				}
			}
			if f.cart[sup] == nil {
				f.cart[sup] = map[string]int{}
			}
			var n int
			_, _ = fmt.Sscanf(qty, "%d", &n)
			f.cart[sup][id] += n
			if !f.omitCartHeader {
				w.Header().Set("X-Cart-Updated", sup)
			}
			http.Redirect(w, r, "/cart/"+sup, http.StatusSeeOther)
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return f, srv
}

func hasTagF(tags []string, q string) bool {
	for _, tag := range tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

func (f *fakeSupplier) totals(id string) (map[string]int, int64) {
	lines := map[string]int{}
	for k, v := range f.cart[id] {
		lines[k] = v
	}
	var total int64
	for pid, q := range lines {
		if pid == "fm-oat" {
			total += 249 * int64(q)
		} else if pid == "gb-oat" {
			total += 229 * int64(q)
		}
	}
	return lines, total
}

func newHTTPTestWorld(t *testing.T, base string) World {
	t.Helper()
	w, err := NewHTTP(base, "")
	if err != nil {
		t.Fatalf("NewHTTP: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func TestHTTPWorldSearchParsingRetryAndEscaping(t *testing.T) {
	f, srv := newFakeSupplier(t)
	f.failSearches = 2
	w := newHTTPTestWorld(t, srv.URL)
	if f.loginUser != "demo" || f.loginPass != "demo" {
		t.Fatalf("login credentials = %q/%q", f.loginUser, f.loginPass)
	}

	snap, err := w.Search(context.Background(), "oat")
	if err != nil {
		t.Fatal(err)
	}
	if f.searchCalls != 3 {
		t.Fatalf("expected 3 search attempts after two 503s, got %d", f.searchCalls)
	}
	if snap.URL != srv.URL+"/search?q=oat" {
		t.Fatalf("snapshot URL = %q", snap.URL)
	}
	// Special characters in a query must be escaped by the client.
	escaped, err := w.Search(context.Background(), "a&b c")
	if err != nil || escaped.URL != srv.URL+"/search?q="+urlEscape("a&b c") {
		t.Fatalf("escaped query URL = %q %v", escaped.URL, err)
	}
	if !strings.EqualFold(snap.Title, "Search & results") {
		t.Fatalf("title was not unescaped: %q", snap.Title)
	}
	var ids []string
	for _, p := range snap.Products {
		ids = append(ids, p.ID)
		if p.Price.Currency != "USD" || p.Supplier == "" || !p.InStock {
			t.Fatalf("parsed product = %+v", p)
		}
	}
	if len(ids) == 0 || ids[0] != "fm-oat" {
		t.Fatalf("search products = %v", ids)
	}
	var oat model.Product
	for _, p := range snap.Products {
		if p.ID == "fm-oat" {
			oat = p
		}
	}
	if oat.Price.Cents != 249 || oat.Name != "Oat Milk 1L" || oat.Selector != "#product-fm-oat" ||
		len(oat.Tags) != 3 || !strings.Contains(oat.Raw, "barista") {
		t.Fatalf("parsed oat product = %+v", oat)
	}
	if strings.Contains(snap.Text, "alert(1)") || strings.Contains(snap.Text, "color:red") {
		t.Fatalf("script/style leaked into page text: %s", snap.Text)
	}
	if snap.Cart.Total.Cents != 0 || snap.AtCheckout {
		t.Fatalf("search cart/checkout = %+v", snap.Cart)
	}
}

func urlEscape(s string) string {
	return strings.NewReplacer(" ", "+", "&", "%26").Replace(s)
}

func TestHTTPWorldFormsRedirectAndCart(t *testing.T) {
	f, srv := newFakeSupplier(t)
	w := newHTTPTestWorld(t, srv.URL)
	ctx := context.Background()

	if _, err := w.Snapshot(ctx); err == nil || !strings.Contains(err.Error(), "no active page") {
		t.Fatalf("Snapshot before navigation error = %v", err)
	}
	listing, err := w.Navigate(ctx, "http://local/supplier/freshmart")
	if err != nil || len(listing.Products) != 5 || listing.Supplier != "freshmart" {
		t.Fatalf("listing = %+v %v", listing, err)
	}
	if listing.Cart.Total.Cents != 0 || listing.AtCheckout {
		t.Fatalf("listing cart = %+v", listing.Cart)
	}
	added, err := w.AddToCart(ctx, "fm-oat", 2)
	if err != nil {
		t.Fatal(err)
	}
	if added.Cart.Total.Cents != 498 || added.Cart.Supplier != "freshmart" {
		t.Fatalf("cart after add = %+v", added.Cart)
	}
	if f.addForm["id"] != "fm-oat" || f.addForm["qty"] != "2" || f.addCalls != 1 {
		t.Fatalf("add form = %+v calls=%d", f.addForm, f.addCalls)
	}
	if f.cartCalls != 0 {
		t.Fatalf("redirect was followed (%d cart page hits); the world should re-read the listing", f.cartCalls)
	}
	again, err := w.AddToCart(ctx, "fm-oat", 3)
	if err != nil || again.Cart.Total.Cents != 1245 {
		t.Fatalf("repeat add = %+v %v", again.Cart, err)
	}
	cart, err := w.Navigate(ctx, srv.URL+"/cart/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if !cart.AtCheckout || cart.Cart.Total.Cents != 1245 {
		t.Fatalf("cart page = %+v %v", cart, err)
	}
	fresh, err := w.Snapshot(ctx)
	if err != nil || fresh.Cart.Total.Cents != 1245 {
		t.Fatalf("snapshot after cart = %+v %v", fresh.Cart, err)
	}
}

func TestHTTPWorldAddErrorsAndNavigationErrors(t *testing.T) {
	f, srv := newFakeSupplier(t)
	w := newHTTPTestWorld(t, srv.URL)
	ctx := context.Background()

	for _, c := range []struct {
		name string
		id   string
		qty  int
		want string
	}{
		{"unknown product", "nope", 1, "unknown product"},
		{"out of stock", "fm-bananas", 1, "out of stock"},
		{"server rejects quantity", "fm-oat", 0, "add returned 409"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := w.AddToCart(ctx, c.id, c.qty)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("AddToCart error = %v, want %q", err, c.want)
			}
		})
	}
	if f.addCalls != 1 {
		t.Fatalf("client-side validation should avoid the network: %d add calls", f.addCalls)
	}

	f.addStatus = 400
	if _, err := w.AddToCart(ctx, "fm-oat", 1); err == nil || !strings.Contains(err.Error(), "add returned 400") {
		t.Fatalf("bad add status error = %v", err)
	}
	f.addStatus = 0
	f.omitCartHeader = true
	if _, err := w.AddToCart(ctx, "fm-oat", 1); err == nil || !strings.Contains(err.Error(), "no supplier in add response") {
		t.Fatalf("missing X-Cart-Updated error = %v", err)
	}

	for _, u := range []string{"", "/", srv.URL + "/supplier/unknown"} {
		if _, err := w.Navigate(ctx, u); err == nil {
			t.Fatalf("Navigate(%q) should fail", u)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := w.Navigate(cancelled, srv.URL+"/supplier/freshmart"); err == nil {
		t.Fatal("cancelled navigation must fail")
	}
	if _, err := w.Search(cancelled, "oat"); err == nil {
		t.Fatal("cancelled search must fail")
	}
	if _, err := w.Snapshot(cancelled); err == nil {
		t.Fatal("cancelled snapshot must fail")
	}
	if _, err := w.AddToCart(cancelled, "fm-oat", 1); err == nil {
		t.Fatal("cancelled add must fail")
	}
}

func TestHTTPWorldBreakerOpensAfterRepeatedFailures(t *testing.T) {
	f, srv := newFakeSupplier(t)
	f.failSearches = 1000
	w := newHTTPTestWorld(t, srv.URL)
	ctx := context.Background()
	if _, err := w.Search(ctx, "oat"); err == nil {
		t.Fatal("first failing search should return an error")
	}
	if f.searchCalls != 3 {
		t.Fatalf("expected 3 attempts on the first search, got %d", f.searchCalls)
	}
	_, err := w.Search(ctx, "oat")
	if err == nil || !strings.Contains(err.Error(), "circuit breaker open") {
		t.Fatalf("breaker error = %v", err)
	}
	if f.searchCalls != 5 {
		t.Fatalf("breaker should stop network calls after 5 failures, got %d", f.searchCalls)
	}
}

func TestHTTPWorldPersistsLoginCookie(t *testing.T) {
	f, srv := newFakeSupplier(t)
	w := newHTTPTestWorld(t, srv.URL)
	if _, err := w.Search(context.Background(), "oat"); err != nil {
		t.Fatal(err)
	}
	if len(f.searchCookies) == 0 {
		t.Fatal("search was not performed")
	}
	for _, c := range f.searchCookies {
		if !strings.Contains(c, "cartwright_session=demo") {
			t.Fatalf("session cookie was not persisted: %q", c)
		}
	}
}

func TestHTTPWorldAddToCartCarriesSessionCookie(t *testing.T) {
	f, srv := newFakeSupplier(t)
	w := newHTTPTestWorld(t, srv.URL)
	if _, err := w.AddToCart(context.Background(), "fm-oat", 1); err != nil {
		t.Fatal(err)
	}
	if len(f.addCookies) == 0 || !strings.Contains(f.addCookies[0], "cartwright_session=demo") {
		t.Fatalf("POST /add dropped the login cookie: %v", f.addCookies)
	}
}

func TestHTTPWorldDetailPriceOfSuppliersAndFactory(t *testing.T) {
	f, srv := newFakeSupplier(t)
	w := newHTTPTestWorld(t, srv.URL)
	detail, err := w.Navigate(context.Background(), srv.URL+"/p/fm-oat")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Products) != 1 || detail.Products[0].ID != "fm-oat" {
		t.Fatalf("detail products = %+v", detail.Products)
	}
	if detail.Products[0].Supplier != "freshmart" || len(detail.Products[0].Tags) != 3 {
		t.Fatalf("catalogue fallback failed: %+v", detail.Products[0])
	}
	if detail.AtCheckout || detail.Cart.Total.Cents != 0 {
		t.Fatalf("detail snapshot = %+v", detail)
	}
	if cents, ok := w.PriceOf("gb-oat"); !ok || cents != 229 {
		t.Fatalf("PriceOf(gb-oat) = (%d,%v)", cents, ok)
	}
	if _, ok := w.PriceOf("missing"); ok {
		t.Fatal("unknown product has a trusted price")
	}
	sups := w.Suppliers()
	if len(sups) != 3 || sups[0].ID != "freshmart" || sups[0].URL != srv.URL+"/supplier/freshmart" {
		t.Fatalf("suppliers = %+v", sups)
	}
	_ = f

	t.Setenv("CARTWRIGHT_SUPPLIER_URL", srv.URL)
	factory, err := New("http", "")
	if err != nil {
		t.Fatal(err)
	}
	defer factory.Close()
	if _, ok := factory.(*HTTPWorld); !ok {
		t.Fatalf("New(http) returned %T", factory)
	}
	if _, err := factory.Search(context.Background(), "eggs"); err != nil {
		t.Fatalf("factory world search: %v", err)
	}
}
