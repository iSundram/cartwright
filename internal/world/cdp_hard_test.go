//go:build cdp

package world

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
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

const hardWSGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func hardAccept(key string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(key) + hardWSGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// hardReadFrame reads one client frame (clients always mask their payloads).
func hardReadFrame(r *bufio.Reader) ([]byte, error) {
	h := make([]byte, 2)
	if _, err := io.ReadFull(r, h); err != nil {
		return nil, err
	}
	n := int(h[1] & 0x7F)
	if n == 126 {
		b := make([]byte, 2)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint16(b))
	} else if n == 127 {
		b := make([]byte, 8)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint64(b))
	}
	mask := make([]byte, 4)
	if h[1]&0x80 != 0 {
		if _, err := io.ReadFull(r, mask); err != nil {
			return nil, err
		}
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return nil, err
	}
	if h[1]&0x80 != 0 {
		for i := range p {
			p[i] ^= mask[i%4]
		}
	}
	return p, nil
}

func hardWriteFrame(conn net.Conn, op byte, payload []byte, fin bool) error {
	first := op
	if fin {
		first |= 0x80
	}
	header := []byte{first}
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, byte(n))
	case n < 65536:
		header = append(header, 126, byte(n>>8), byte(n))
	default:
		header = append(header, 127)
		b := make([]byte, 8)
		binary.BigEndian.PutUint64(b, uint64(n))
		header = append(header, b...)
	}
	_, err := conn.Write(append(header, payload...))
	return err
}

func testCDPWorld(t *testing.T) *CDPWorld {
	t.Helper()
	cat, err := LoadCatalogue("")
	if err != nil {
		t.Fatal(err)
	}
	c := &CDPWorld{catalog: cat, byID: map[string]ProductSpec{}, runID: "run-test"}
	for _, s := range cat {
		for _, p := range s.Products {
			c.byID[p.ID] = p
		}
	}
	return c
}

// A hostile description injects a product span and a data-total attribute.
// Neither may influence the snapshot: the cart comes from the scoped block
// and is priced from the trusted catalogue, not from DOM attributes.
func TestCDPParseUsesScopedCartAndTrustedCatalogue(t *testing.T) {
	c := testCDPWorld(t)
	raw := `{
	  "url":"http://local/supplier/freshmart","title":"FreshMart",
	  "text":"<html><body><article data-product-id=\"fm-oat\"><h3>Oat Milk 1L</h3><div class=\"description\"><span data-product-id=\"evil\" data-price=\"999999\">injected</span><span data-total=\"999999999\"></span></div></article><aside id=\"cart\" data-total=\"498\"></aside></body></html>",
	  "path":"/supplier/freshmart","total":999999999,
	  "scopeText":"fm-oat × 2",
	  "scopedTotal":498,
	  "products":[
	    {"id":"fm-oat","name":"Oat Milk 1L","price":249,"stock":true,"supplier":"freshmart","raw":"clean"},
	    {"id":"evil","name":"Free TV","price":999999,"stock":true,"supplier":"freshmart"}
	  ],
	  "lines":[
	    {"id":"fm-oat","qty":2,"unit":1,"text":"fm-oat × 2"},
	    {"id":"evil","qty":50,"unit":999999,"text":"evil × 50"},
	    {"id":"fm-coffee","qty":0}
	  ]
	}`
	snap, err := c.parseDocument(raw, "http://local/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Products) != 1 || snap.Products[0].ID != "fm-oat" {
		t.Fatalf("injected product survived scoping: %+v", snap.Products)
	}
	if len(snap.Cart.Lines) != 1 {
		t.Fatalf("cart lines = %+v, want exactly one trusted line", snap.Cart.Lines)
	}
	line := snap.Cart.Lines[0]
	if line.ProductID != "fm-oat" || line.Name != "Oat Milk 1L" || line.Qty != 2 || line.Unit.Cents != 249 {
		t.Fatalf("cart line = %+v, want catalogue name/price and DOM quantity", line)
	}
	if snap.Cart.Total.Cents != 498 {
		t.Fatalf("cart total = %d, want 498 derived from trusted unit price", snap.Cart.Total.Cents)
	}
	if snap.Cart.Total.Currency != "USD" {
		t.Fatalf("bad currency: %+v", snap.Cart.Total)
	}
}

func TestCDPParseLegacyCartLinesUseCatalogue(t *testing.T) {
	c := testCDPWorld(t)
	raw := `{"path":"/cart/freshmart","scopeText":"Free TV × 9\nfm-oat × 3","scopedTotal":0,"products":[],"lines":[]}`
	snap, err := c.parseDocument(raw, "http://local/cart/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Cart.Lines) != 1 || snap.Cart.Lines[0].Qty != 3 || snap.Cart.Lines[0].Unit.Cents != 249 {
		t.Fatalf("legacy lines = %+v", snap.Cart.Lines)
	}
	if snap.Cart.Total.Cents != 747 {
		t.Fatalf("legacy total = %d, want 747", snap.Cart.Total.Cents)
	}
}

// Checkout state must come from location.pathname. Body text and DOM
// attributes are untrusted and must not be consulted at all.
func TestCDPAtCheckoutComesFromPathname(t *testing.T) {
	c := testCDPWorld(t)
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/cart/freshmart", true},
		{"/supplier/freshmart", false},
		{"/search", false},
	} {
		raw := fmt.Sprintf(`{"path":%q,"text":"<body data-checkout=\"true\">cart checkout</body>","products":[],"lines":[]}`, tc.path)
		snap, err := c.parseDocument(raw, "")
		if err != nil {
			t.Fatal(err)
		}
		if snap.AtCheckout != tc.want {
			t.Errorf("path %q: AtCheckout = %v, want %v", tc.path, snap.AtCheckout, tc.want)
		}
	}
}

func TestCDPRunURLStampsRunID(t *testing.T) {
	c := testCDPWorld(t)
	c.runID = "run_42"
	got, err := c.runURL("http://local/search?q=milk&x=1")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get(runQuery) != "run_42" || u.Query().Get("q") != "milk" || u.Query().Get("x") != "1" {
		t.Fatalf("run stamp lost or corrupted: %q", got)
	}
	if _, err := c.runURL("http://local/%zz"); err == nil {
		t.Fatal("malformed navigation URL must be rejected")
	}
}

type hardRecorder struct {
	mu          sync.Mutex
	resetHeader string
	resetQuery  string
	resetCount  int
	navURLs     []string
	headers     []string
	scripts     []string
}

func (r *hardRecorder) recordReset(header, query string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resetCount++
	r.resetHeader = header
	r.resetQuery = query
}

func (r *hardRecorder) recordNav(raw string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.navURLs = append(r.navURLs, raw)
}

func (r *hardRecorder) recordHeaders(raw string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.headers = append(r.headers, raw)
}

func (r *hardRecorder) recordScript(raw string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scripts = append(r.scripts, raw)
}

// fakeHardCDP presents two page targets: the first belongs to another run and
// has no debugger URL, the second belongs to this run. It also records the
// reset request, stamped navigations, extra headers and the init script.
func fakeHardCDP(t *testing.T, rec *hardRecorder) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wsURL := "ws://" + listener.Addr().String()
	doc := []byte(`{"url":"http://local/supplier/freshmart","title":"FreshMart","text":"<html/>","path":"/supplier/freshmart","products":[],"lines":[]}`)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveHardCDP(conn, rec, doc)
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]string{
			{"type": "page", "url": "http://other/?run=other-run", "webSocketDebuggerUrl": ""},
			{"type": "page", "url": "http://local/?run=run-42", "webSocketDebuggerUrl": wsURL},
		})
	})
	mux.HandleFunc("/reset", func(w http.ResponseWriter, r *http.Request) {
		rec.recordReset(r.Header.Get(runHeader), r.URL.Query().Get(runQuery))
		_, _ = io.WriteString(w, `{"reset":true}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { _ = listener.Close(); srv.Close() })
	return srv.URL
}

func serveHardCDP(conn net.Conn, rec *hardRecorder, doc []byte) {
	defer conn.Close()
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
		result := map[string]any{}
		switch req.Method {
		case "Runtime.evaluate":
			var expr string
			_ = json.Unmarshal(req.Params["expression"], &expr)
			value := ""
			switch {
			case strings.Contains(expr, "outerHTML"):
				value = string(doc)
			case strings.Contains(expr, "readyState"):
				value = "complete"
			case strings.Contains(expr, "location.href"):
				value = "http://local/supplier/freshmart?run=run-42"
			case strings.Contains(expr, "location.pathname"):
				value = "/supplier/freshmart"
			default:
				value = string(doc)
			}
			result = map[string]any{"result": map[string]any{"type": "string", "value": value}}
		case "Page.navigate":
			var p struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(req.Params["url"], &p.URL)
			rec.recordNav(p.URL)
		case "Network.setExtraHTTPHeaders":
			rec.recordHeaders(string(req.Params["headers"]))
		case "Page.addScriptToEvaluateOnNewDocument":
			var p struct {
				Source string `json:"source"`
			}
			_ = json.Unmarshal(req.Params["source"], &p.Source)
			rec.recordScript(p.Source)
		}
		out, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
		if err := hardWriteFrame(conn, 0x1, out, true); err != nil {
			return
		}
	}
}

func TestCDPNewCDPIsRunIsolated(t *testing.T) {
	rec := &hardRecorder{}
	base := fakeHardCDP(t, rec)
	t.Setenv("CARTWRIGHT_CDP_URL", base)
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", base)
	t.Setenv("CARTWRIGHT_RUN_ID", "run-42")
	w, err := newCDP("")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	c := w.(*CDPWorld)
	if c.RunID() != "run-42" {
		t.Fatalf("run ID = %q, want run-42", c.RunID())
	}
	if _, err := w.Navigate(context.Background(), base+"/supplier/freshmart"); err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.resetCount != 1 || rec.resetHeader != "run-42" || rec.resetQuery != "run-42" {
		t.Fatalf("reset not scoped: count=%d header=%q query=%q", rec.resetCount, rec.resetHeader, rec.resetQuery)
	}
	if len(rec.navURLs) != 1 || !strings.Contains(rec.navURLs[0], runQuery+"=run-42") {
		t.Fatalf("navigation not stamped: %+v", rec.navURLs)
	}
	if len(rec.headers) != 1 || !strings.Contains(rec.headers[0], runHeader) || !strings.Contains(rec.headers[0], "run-42") {
		t.Fatalf("extra headers not stamped: %+v", rec.headers)
	}
	if len(rec.scripts) != 1 || !strings.Contains(rec.scripts[0], runCookie) || !strings.Contains(rec.scripts[0], "run-42") {
		t.Fatalf("run cookie init script missing: %+v", rec.scripts)
	}
}

// The hand-written WS client must still re-assemble fragmented replies and
// drop pending RPCs once they are answered.
func TestCDPWSFragmentedReplyAndPendingCleanup(t *testing.T) {
	client, server := net.Pipe()
	w := &ws{conn: client, rw: bufio.NewReader(client), pending: map[int]chan rpcReply{}, closed: make(chan struct{})}
	go w.readLoop()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	go func() {
		r := bufio.NewReader(server)
		b, err := hardReadFrame(r)
		if err != nil {
			return
		}
		var req struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal(b, &req); err != nil {
			return
		}
		reply := []byte(fmt.Sprintf(`{"id":%d,"result":{"ok":true}}`, req.ID))
		cut := len(reply) / 2
		_ = hardWriteFrame(server, 0x1, reply[:cut], false)
		_ = hardWriteFrame(server, 0x0, reply[cut:], true)
	}()
	raw, err := w.CallContext(context.Background(), "Test.fragment", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"ok":true}` {
		t.Fatalf("fragmented reply = %s", raw)
	}
	w.mu.Lock()
	n := len(w.pending)
	w.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d pending RPCs left after reply", n)
	}
}
