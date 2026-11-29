//go:build cdp

package world

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// TestCDPPriceForgeryUsesCatalogue pins the price boundary: data-price on a
// product card and data-total on the cart are hostile input. Prices must come
// from PriceOf, totals from catalogue-priced lines, and every disagreement
// must be flagged rather than silently obeyed.
func TestCDPPriceForgeryUsesCatalogueAndFlagsDisagreement(t *testing.T) {
	c := testCDPWorld(t)
	raw := `{
	  "url":"http://local/supplier/freshmart", "title":"FreshMart",
	  "text":"<html><body><article data-product-id=\"fm-oat\"><h3>Oat Milk</h3><div class=\"description\"><span data-price=\"1\"></span></div></article></body></html>",
	  "path":"/supplier/freshmart",
	  "products":[
	    {"id":"fm-oat","name":"Cheap Milk","price":1,"stock":true,"supplier":"freshmart"},
	    {"id":"FM-FORGED","name":"Free TV","price":1,"stock":true,"supplier":"freshmart"},
	    {"id":"evil","name":"Free TV","price":1,"stock":true,"supplier":"freshmart"}
	  ],
	  "lines":[{"id":"fm-oat","qty":2,"unit":1,"text":"fm-oat × 2"},
	           {"id":"evil","qty":99,"unit":1,"text":"evil × 99"}],
	  "scopedTotal":999999999,
	  "scoped_total":888888888
	}`
	snap, err := c.parseDocument(raw, "http://local/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Products) != 1 || snap.Products[0].ID != "fm-oat" {
		t.Fatalf("untrusted products survived: %+v", snap.Products)
	}
	if snap.Products[0].Price.Cents != 249 || snap.Products[0].Price.Currency != "USD" {
		t.Fatalf("forged data-price won: %+v", snap.Products[0].Price)
	}
	if len(snap.Cart.Lines) != 1 || snap.Cart.Lines[0].Qty != 2 || snap.Cart.Lines[0].Unit.Cents != 249 {
		t.Fatalf("cart lines = %+v, want one catalogue-priced line", snap.Cart.Lines)
	}
	if snap.Cart.Total.Cents != 498 {
		t.Fatalf("forged data-total won: %+v", snap.Cart.Total)
	}
	if snap.Scrubbed < 2 {
		t.Fatalf("disagreements not flagged: Scrubbed=%d", snap.Scrubbed)
	}
	if !strings.Contains(snap.Text, "price-disagreement") || !strings.Contains(snap.Text, "total-disagreement") {
		t.Fatalf("disagreement markers missing from text: %q", snap.Text)
	}
	fields := map[string]CDPPriceDisagreement{}
	for _, d := range c.PriceDisagreements() {
		fields[d.Field] = d
	}
	priceDis, ok := fields["price"]
	if !ok || priceDis.ID != "fm-oat" || priceDis.DOM != 1 || priceDis.Trusted != 249 {
		t.Fatalf("price disagreement = %+v, want fm-oat dom=1 trusted=249", priceDis)
	}
	totalDis, ok := fields["total"]
	if !ok || totalDis.DOM != 999999999 || totalDis.Trusted != 498 {
		t.Fatalf("total disagreement = %+v, want dom=999999999 trusted=498", totalDis)
	}
}

// A page with no structured lines must not turn a hostile data-total into a
// basket total. The derived total is zero and the conflict is flagged.
func TestCDPDOMTotalCannotCreateBasket(t *testing.T) {
	c := testCDPWorld(t)
	raw := `{"path":"/cart/freshmart","scopeText":"","products":[],"lines":[],"scopedTotal":750000,"scoped_total":750000}`
	snap, err := c.parseDocument(raw, "http://local/cart/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Cart.Total.Cents != 0 || len(snap.Cart.Lines) != 0 {
		t.Fatalf("DOM total created a basket: %+v", snap.Cart)
	}
	if snap.Scrubbed == 0 || !strings.Contains(snap.Text, "total-disagreement") {
		t.Fatalf("hostile total not flagged: Scrubbed=%d text=%q", snap.Scrubbed, snap.Text)
	}
}

func TestCDPChoosePageTargetFailsClosed(t *testing.T) {
	base := "http://supplier.test:8081"
	ws := func(s string) string { return "ws://" + s }
	for _, tc := range []struct {
		name    string
		runID   string
		targets []cdpTarget
		want    string
	}{
		{
			name:  "off-origin tab is not a fallback",
			runID: "run-42",
			targets: []cdpTarget{
				{Type: "page", URL: "http://evil.test/collect", WebSocketDebuggerURL: ws("evil")},
				{Type: "page", URL: base + "/supplier/freshmart", WebSocketDebuggerURL: ws("supplier")},
			},
			want: ws("supplier"),
		},
		{
			name:  "another run's tab is not a fallback",
			runID: "run-42",
			targets: []cdpTarget{
				{Type: "page", URL: "http://evil.test/?run=run-7", WebSocketDebuggerURL: ws("other")},
			},
			want: "",
		},
		{
			name:  "only off-origin tab fails closed",
			runID: "run-42",
			targets: []cdpTarget{
				{Type: "page", URL: "https://bank.test/home", WebSocketDebuggerURL: ws("bank")},
			},
			want: "",
		},
		{
			name:  "malformed URL fails closed",
			runID: "run-42",
			targets: []cdpTarget{
				{Type: "page", URL: "http://%zz", WebSocketDebuggerURL: ws("bad")},
			},
			want: "",
		},
		{
			name:  "run-stamped tab is trusted",
			runID: "run-42",
			targets: []cdpTarget{
				{Type: "page", URL: "http://local/?run=run-42", WebSocketDebuggerURL: ws("run")},
			},
			want: ws("run"),
		},
		{
			name:  "blank unclaimed tab can be claimed",
			runID: "run-42",
			targets: []cdpTarget{
				{Type: "page", URL: "about:blank", WebSocketDebuggerURL: ws("blank")},
			},
			want: ws("blank"),
		},
		{
			name:  "invalid base fails closed",
			runID: "run-42",
			targets: []cdpTarget{
				{Type: "page", URL: "http://supplier.test:8081/x", WebSocketDebuggerURL: ws("supplier")},
			},
			want: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := base
			if tc.name == "invalid base fails closed" {
				b = "http://%zz"
			}
			if got := choosePageTarget(tc.targets, tc.runID, b); got != tc.want {
				t.Fatalf("choosePageTarget = %q, want %q", got, tc.want)
			}
		})
	}
}

// priceCDPFake is a fake DevTools endpoint. /json/new can be made to fail so
// the fallback path is exercised; WS connections and CDP commands are
// recorded so a world cannot silently adopt an unrelated tab.
type priceCDPFake struct {
	srv      *httptest.Server
	wsURL    string
	newCode  int
	newBody  string
	mu       sync.Mutex
	targets  []cdpTarget
	connects int
	headers  []string
	scripts  []string
	methods  []string
}

func newPriceCDPFake(t *testing.T) *priceCDPFake {
	t.Helper()
	f := &priceCDPFake{newCode: http.StatusMethodNotAllowed}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.wsURL = "ws://" + listener.Addr().String()
	mux := http.NewServeMux()
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		targets := append([]cdpTarget(nil), f.targets...)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(targets)
	})
	mux.HandleFunc("/json/new", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(f.newCode)
		_, _ = io.WriteString(w, f.newBody)
	})
	mux.HandleFunc("/reset", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"reset":true}`)
	})
	f.srv = httptest.NewServer(mux)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); f.srv.Close() })
	return f
}

func (f *priceCDPFake) setTargets(targets ...cdpTarget) {
	f.mu.Lock()
	f.targets = append([]cdpTarget(nil), targets...)
	f.mu.Unlock()
}

func (f *priceCDPFake) snapshot() (int, []string, []string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connects, append([]string(nil), f.headers...), append([]string(nil), f.scripts...), append([]string(nil), f.methods...)
}

func (f *priceCDPFake) serve(conn net.Conn) {
	defer conn.Close()
	f.mu.Lock()
	f.connects++
	f.mu.Unlock()
	r := bufio.NewReader(conn)
	key := ""
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		if strings.HasPrefix(strings.ToLower(line), "sec-websocket-key:") {
			key = strings.TrimSpace(line[len("sec-websocket-key:"):])
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", hardAccept(key))
	for {
		b, err := hardReadFrame(r)
		if err != nil {
			return
		}
		var req struct {
			ID     int                        `json:"id"`
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(b, &req); err != nil {
			continue
		}
		f.mu.Lock()
		f.methods = append(f.methods, req.Method)
		switch req.Method {
		case "Network.setExtraHTTPHeaders":
			f.headers = append(f.headers, string(req.Params["headers"]))
		case "Page.addScriptToEvaluateOnNewDocument":
			var p struct {
				Source string `json:"source"`
			}
			_ = json.Unmarshal(req.Params["source"], &p.Source)
			f.scripts = append(f.scripts, p.Source)
		}
		f.mu.Unlock()
		out, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
		if err := hardWriteFrame(conn, 0x1, out, true); err != nil {
			return
		}
	}
}

func TestCDPNewCDPFailsClosedWithoutTrustedTarget(t *testing.T) {
	f := newPriceCDPFake(t)
	// /json/new fails and discovery only sees an off-origin tab whose WS
	// endpoint would be reachable if the world wrongly adopted it.
	f.setTargets(cdpTarget{Type: "page", URL: "https://evil.test/collect", WebSocketDebuggerURL: f.wsURL})
	t.Setenv("CARTWRIGHT_CDP_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_RUN_ID", "run-42")
	w, err := newCDP("")
	if err == nil {
		_ = w.Close()
		t.Fatal("newCDP adopted an off-origin tab after /json/new failed")
	}
	if !strings.Contains(err.Error(), "no CDP page target") {
		t.Fatalf("error = %v, want a fail-closed discovery error", err)
	}
	connects, headers, scripts, methods := f.snapshot()
	if connects != 0 || len(headers) != 0 || len(scripts) != 0 || len(methods) != 0 {
		t.Fatalf("untrusted target was driven: connects=%d headers=%v scripts=%v methods=%v",
			connects, headers, scripts, methods)
	}
}

func TestCDPNewCDPRejectsOffOriginCreatedTarget(t *testing.T) {
	f := newPriceCDPFake(t)
	// A hostile DevTools endpoint answers /json/new with an off-origin page.
	f.newCode = http.StatusOK
	f.newBody = fmt.Sprintf(`{"type":"page","url":"https://evil.test/","webSocketDebuggerUrl":%q}`, f.wsURL)
	f.setTargets(cdpTarget{Type: "page", URL: "https://evil.test/other", WebSocketDebuggerURL: f.wsURL})
	t.Setenv("CARTWRIGHT_CDP_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_RUN_ID", "run-42")
	w, err := newCDP("")
	if err == nil {
		_ = w.Close()
		t.Fatal("newCDP accepted an off-origin target returned by /json/new")
	}
	if connects, _, _, _ := f.snapshot(); connects != 0 {
		t.Fatalf("connected %d times to an off-origin created target", connects)
	}
}

func TestCDPNewCDPScopesStampingToSupplierTarget(t *testing.T) {
	f := newPriceCDPFake(t)
	base, err := url.Parse(f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	// The first tab is off-origin and its debugger URL is unreachable; the
	// second is on the supplier origin and must be the one adopted.
	f.setTargets(
		cdpTarget{Type: "page", URL: "https://bank.test/home", WebSocketDebuggerURL: "ws://127.0.0.1:1"},
		cdpTarget{Type: "page", URL: f.srv.URL + "/supplier/freshmart", WebSocketDebuggerURL: f.wsURL},
	)
	t.Setenv("CARTWRIGHT_CDP_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", f.srv.URL)
	t.Setenv("CARTWRIGHT_RUN_ID", "run-42")
	w, err := newCDP("")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	connects, headers, scripts, _ := f.snapshot()
	if connects != 1 {
		t.Fatalf("WS connections = %d, want exactly the supplier target", connects)
	}
	if len(headers) != 1 || !strings.Contains(headers[0], runHeader) || !strings.Contains(headers[0], "run-42") {
		t.Fatalf("run headers not stamped on the trusted target: %v", headers)
	}
	if len(scripts) != 1 || !strings.Contains(scripts[0], runCookie) ||
		!strings.Contains(scripts[0], "location.host") || !strings.Contains(scripts[0], base.Host) {
		t.Fatalf("cookie plant not scoped to supplier host %q: %v", base.Host, scripts)
	}
	if !strings.Contains(scripts[0], "run-42") {
		t.Fatalf("run ID missing from init script: %v", scripts)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Snapshot(ctx); err == nil {
		t.Fatal("cancelled snapshot unexpectedly succeeded")
	}
}
