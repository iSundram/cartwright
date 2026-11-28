//go:build cdp

package tests

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/world"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func accept(key string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(key) + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

type frame struct {
	payload []byte
}

func readFrame(r *bufio.Reader) (frame, error) {
	h := make([]byte, 2)
	if _, err := readFull(r, h); err != nil {
		return frame{}, err
	}
	n := int(h[1] & 0x7F)
	if n == 126 {
		b := make([]byte, 2)
		_, _ = readFull(r, b)
		n = int(binary.BigEndian.Uint16(b))
	} else if n == 127 {
		b := make([]byte, 8)
		_, _ = readFull(r, b)
		n = int(binary.BigEndian.Uint64(b))
	}
	mask := make([]byte, 4)
	_, _ = readFull(r, mask)
	p := make([]byte, n)
	_, _ = readFull(r, p)
	for i := range p {
		p[i] ^= mask[i%4]
	}
	return frame{payload: p}, nil
}

func readFull(r *bufio.Reader, b []byte) (int, error) {
	total := 0
	for total < len(b) {
		n, err := r.Read(b[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func writeFrame(c net.Conn, payload []byte) error {
	header := []byte{0x81}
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
	_, err := c.Write(append(header, payload...))
	return err
}

func fakeCDPServer(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wsURL := "ws://" + listener.Addr().String()
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]string{{"type": "page", "webSocketDebuggerUrl": wsURL}})
	})

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveFakeCDP(conn)
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); srv.Close() })
	return srv.URL
}

func serveFakeCDP(conn net.Conn) {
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
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept(key))

	doc := map[string]any{
		"url": "http://local/supplier/freshmart", "title": "FreshMart",
		"text": "<article>Oat Milk</article>",
		"path": "/supplier/freshmart", "total": 0,
		"products": []map[string]any{{
			"id": "fm-oat", "name": "Oat Milk 1L", "price": 249,
			"stock": true, "supplier": "freshmart", "raw": "clean",
		}},
	}
	docJSON, _ := json.Marshal(doc)
	for {
		f, err := readFrame(r)
		if err != nil {
			return
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Expression string `json:"expression"`
			} `json:"params"`
		}
		if err := json.Unmarshal(f.payload, &req); err != nil {
			continue
		}
		value := ""
		if req.Method == "Runtime.evaluate" {
			switch {
			case strings.Contains(req.Params.Expression, "readyState"):
				value = "complete"
			case strings.Contains(req.Params.Expression, "outerHTML"):
				value = string(docJSON)
			case strings.Contains(req.Params.Expression, "querySelector"):
				value = "ok"
			case strings.Contains(req.Params.Expression, "location.href"):
				value = "http://local/supplier/freshmart"
			case strings.Contains(req.Params.Expression, "location.pathname"):
				value = "/supplier/freshmart"
			default:
				value = string(docJSON)
			}
		}
		resp := fmt.Sprintf(`{"id":%d,"result":{"result":{"type":"string","value":%s}}}`, req.ID, mustQuote(value))
		_ = writeFrame(conn, []byte(resp))
	}
}

func mustQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestCDPWorldAgainstFakeDevTools(t *testing.T) {
	t.Setenv("CARTWRIGHT_CDP_URL", fakeCDPServer(t))
	t.Setenv("CARTWRIGHT_SUPPLIER_URL", "http://local")
	w, err := world.New("cdp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	snap, err := w.Navigate(context.Background(), "http://local/supplier/freshmart")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Products) != 1 || snap.Products[0].ID != "fm-oat" {
		t.Fatalf("bad snapshot: %+v", snap.Products)
	}
	if snap.Products[0].Price.Cents != 249 {
		t.Fatalf("bad price: %+v", snap.Products[0].Price)
	}
}
