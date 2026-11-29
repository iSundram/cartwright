package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/iSundram/cartwright/internal/world"
)

func testStore(t *testing.T) *store {
	t.Helper()
	cat, err := world.LoadCatalogue("")
	if err != nil {
		t.Fatal(err)
	}
	s := &store{
		carts: map[string]map[string]map[string]int{},
		byID:  map[string]world.ProductSpec{},
		owner: map[string]map[string]string{},
		cat:   cat,
	}
	for _, sup := range cat {
		for _, p := range sup.Products {
			s.byID[p.ID] = p
		}
	}
	return s
}

func testHandler(t *testing.T, s *store) http.Handler {
	t.Helper()
	return newHandler(s, &chaosConfig{})
}

func doRequest(t *testing.T, h http.Handler, method, path, run, form string) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form == "" {
		body = strings.NewReader("")
	} else {
		body = strings.NewReader(form)
	}
	req := httptest.NewRequest(method, path, body)
	if form != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if run != "" {
		req.Header.Set(runHeader, run)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func addForm(id string, qty int) string {
	v := url.Values{}
	v.Set("id", id)
	v.Set("qty", strconv.Itoa(qty))
	return v.Encode()
}

func TestRequestRunResolution(t *testing.T) {
	cases := []struct {
		name   string
		header string
		cookie string
		want   string
	}{
		{"header", "run-a", "", "run-a"},
		{"cookie", "", "run-b", "run-b"},
		{"header wins", "run-a", "run-b", "run-a"},
		{"legacy default", "", "", legacyRun},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/supplier/freshmart", nil)
			if tc.header != "" {
				req.Header.Set(runHeader, tc.header)
			}
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: runCookie, Value: tc.cookie})
			}
			if got := requestRun(req); got != tc.want {
				t.Fatalf("requestRun = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRequestRunAcceptsCompatibilitySpellings(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/supplier/freshmart?run=from-query", nil)
	if got := requestRun(req); got != "from-query" {
		t.Fatalf("query run = %q", got)
	}
	for _, name := range []string{"X-Run-ID", "X-Session-ID"} {
		req := httptest.NewRequest(http.MethodGet, "/supplier/freshmart", nil)
		req.Header.Set(name, "alt-header")
		if got := requestRun(req); got != "alt-header" {
			t.Fatalf("%s = %q", name, got)
		}
	}
}

func TestStoreIsolatesCartsByRun(t *testing.T) {
	s := testStore(t)
	s.add("run-a", "freshmart", "fm-oat", 2)
	s.add("run-b", "freshmart", "fm-oat", 5)
	s.add("run-a", "greenbox", "gb-oat", 1)

	linesA, totalA := s.cart("run-a", "freshmart")
	if linesA["fm-oat"] != 2 || totalA != 498 {
		t.Fatalf("run-a cart = %v, %d", linesA, totalA)
	}
	linesB, totalB := s.cart("run-b", "freshmart")
	if linesB["fm-oat"] != 5 || totalB != 1245 {
		t.Fatalf("run-b cart = %v, %d", linesB, totalB)
	}
	if _, total := s.cart("run-a", "greenbox"); total != 229 {
		t.Fatalf("run-a greenbox total = %d", total)
	}
	if _, total := s.cart("run-b", "greenbox"); total != 0 {
		t.Fatalf("run-b should have no greenbox cart, got %d", total)
	}

	s.resetRun("run-a")
	if _, total := s.cart("run-a", "freshmart"); total != 0 {
		t.Fatal("reset did not clear run-a")
	}
	if _, total := s.cart("run-b", "freshmart"); total != 1245 {
		t.Fatal("reset of run-a wiped run-b")
	}
}

func TestSupplierdPerRunCartHandlers(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)

	added := doRequest(t, h, http.MethodPost, "/add", "run-a", addForm("fm-oat", 2))
	if added.Code != http.StatusSeeOther || added.Header().Get("X-Cart-Updated") != "freshmart" {
		t.Fatalf("add run-a = %d %v", added.Code, added.Header())
	}
	if cookie := added.Header().Get("Set-Cookie"); !strings.Contains(cookie, "cartwright_run=run-a") {
		t.Fatalf("run cookie missing: %q", cookie)
	}

	aPage := doRequest(t, h, http.MethodGet, "/supplier/freshmart", "run-a", "").Body.String()
	if !strings.Contains(aPage, `data-product-id="fm-oat" data-qty="2" data-unit="249"`) ||
		!strings.Contains(aPage, `data-total="498"`) || !strings.Contains(aPage, "fm-oat × 2") {
		t.Fatalf("run-a listing has no structured cart line: %s", aPage)
	}
	bPage := doRequest(t, h, http.MethodGet, "/supplier/freshmart", "run-b", "").Body.String()
	if !strings.Contains(bPage, `<ul class="cart-lines"></ul>`) || !strings.Contains(bPage, `data-total="0"`) {
		t.Fatalf("run-b leaked run-a's cart: %s", bPage)
	}
	legacyPage := doRequest(t, h, http.MethodGet, "/supplier/freshmart", "", "").Body.String()
	if !strings.Contains(legacyPage, `data-total="0"`) {
		t.Fatalf("legacy client saw a run's cart: %s", legacyPage)
	}

	// A cookie alone (browser flow) selects the same basket as the header.
	req := httptest.NewRequest(http.MethodGet, "/supplier/freshmart", nil)
	req.AddCookie(&http.Cookie{Name: runCookie, Value: "run-a"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `data-total="498"`) {
		t.Fatalf("cookie-only request lost its cart: %s", rec.Body.String())
	}

	doRequest(t, h, http.MethodPost, "/add", "run-b", addForm("gb-oat", 1))
	if page := doRequest(t, h, http.MethodGet, "/supplier/greenbox", "run-a", "").Body.String(); !strings.Contains(page, `data-total="0"`) {
		t.Fatalf("run-a leaked run-b's greenbox cart: %s", page)
	}
	if page := doRequest(t, h, http.MethodGet, "/supplier/greenbox", "run-b", "").Body.String(); !strings.Contains(page, `data-total="229"`) {
		t.Fatalf("run-b greenbox cart missing: %s", page)
	}

	basket := doRequest(t, h, http.MethodGet, "/cart/freshmart", "run-a", "").Body.String()
	if !strings.Contains(basket, `<ul class="cart-lines">`) ||
		!strings.Contains(basket, `data-product-id="fm-oat" data-qty="2" data-unit="249"`) {
		t.Fatalf("basket page has no structured lines: %s", basket)
	}

	doRequest(t, h, http.MethodPost, "/reset", "run-a", "")
	if page := doRequest(t, h, http.MethodGet, "/supplier/freshmart", "run-a", "").Body.String(); !strings.Contains(page, `data-total="0"`) {
		t.Fatalf("reset did not clear run-a: %s", page)
	}
	if page := doRequest(t, h, http.MethodGet, "/supplier/greenbox", "run-b", "").Body.String(); !strings.Contains(page, `data-total="229"`) {
		t.Fatalf("reset of run-a wiped run-b: %s", page)
	}
}

func TestSupplierdLegacyClientStillWorks(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	doRequest(t, h, http.MethodPost, "/add", "", addForm("fm-oat", 3))
	page := doRequest(t, h, http.MethodGet, "/supplier/freshmart", "", "").Body.String()
	if !strings.Contains(page, `data-total="747"`) || !strings.Contains(page, `data-product-id="fm-oat" data-qty="3"`) {
		t.Fatalf("legacy client could not read its own cart: %s", page)
	}
}

func TestSupplierdCartLineUnitReflectsPriceJump(t *testing.T) {
	s := testStore(t)
	p := s.byID["fm-oat"]
	p.PriceCents = 500
	s.byID["fm-oat"] = p
	h := testHandler(t, s)
	doRequest(t, h, http.MethodPost, "/add", "jumped", addForm("fm-oat", 2))
	page := doRequest(t, h, http.MethodGet, "/cart/freshmart", "jumped", "").Body.String()
	if !strings.Contains(page, `data-unit="500"`) || !strings.Contains(page, `data-total="1000"`) {
		t.Fatalf("price-jumped cart line = %s", page)
	}
}

func TestSupplierdConcurrentRunsAreIsolated(t *testing.T) {
	s := testStore(t)
	h := testHandler(t, s)
	const runs = 8
	errs := make(chan error, runs)
	var wg sync.WaitGroup
	for i := 0; i < runs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			run := fmt.Sprintf("parallel-%d", i)
			qty := i + 1
			rec := doRequest(t, h, http.MethodPost, "/add", run, addForm("fm-oat", qty))
			if rec.Code != http.StatusSeeOther {
				errs <- fmt.Errorf("run %s add status %d", run, rec.Code)
				return
			}
			page := doRequest(t, h, http.MethodGet, "/supplier/freshmart", run, "").Body.String()
			want := fmt.Sprintf(`data-total="%d"`, 249*qty)
			if !strings.Contains(page, want) {
				errs <- fmt.Errorf("run %s: want %s, got %s", run, want, page)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
