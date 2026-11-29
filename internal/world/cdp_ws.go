//go:build cdp

package world

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ws is a minimal RFC 6455 client. It exists so the cdp build stays
// standard-library only: no websocket module to download at judging time.
type ws struct {
	conn    net.Conn
	rw      *bufio.Reader
	mu      sync.Mutex
	pending map[int]chan rpcReply
	next    int
	closed  chan struct{}
}

type rpcReply struct {
	result json.RawMessage
	err    error
}

type rpcMessage struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func dialWS(raw string) (*ws, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, fmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(u.Hostname(), port), 5*time.Second)
	if err != nil {
		return nil, err
	}
	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, err
	}
	rw := bufio.NewReader(conn)
	status := ""
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if status == "" {
			status = strings.TrimSpace(line)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if !strings.Contains(status, "101") {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket upgrade failed: %s", status)
	}
	w := &ws{
		conn: conn, rw: rw, pending: map[int]chan rpcReply{}, closed: make(chan struct{}),
	}
	go w.readLoop()
	return w, nil
}

func (w *ws) readLoop() {
	defer close(w.closed)
	var frag []byte
	var fragOp byte
	for {
		fin, op, payload, err := w.readFrame()
		if err != nil {
			w.failAll(err)
			return
		}
		if op == 0x0 || !fin {
			if op == 0x0 {
				frag = append(frag, payload...)
			} else {
				fragOp, frag = op, append([]byte(nil), payload...)
			}
			if !fin {
				continue
			}
			payload, op, frag, fragOp = frag, fragOp, nil, 0
		}
		switch op {
		case 0x8: // close
			w.failAll(fmt.Errorf("websocket closed"))
			return
		case 0x9: // ping -> pong
			_ = w.writeFrame(0xA, payload)
			continue
		case 0x1, 0x2:
		default:
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		if msg.ID == 0 {
			continue // event
		}
		w.mu.Lock()
		ch := w.pending[msg.ID]
		delete(w.pending, msg.ID)
		w.mu.Unlock()
		if ch == nil {
			continue
		}
		reply := rpcReply{result: msg.Result}
		if msg.Error != nil {
			reply.err = fmt.Errorf("cdp: %s", msg.Error.Message)
		}
		ch <- reply
	}
}

func (w *ws) failAll(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, ch := range w.pending {
		ch <- rpcReply{err: err}
		delete(w.pending, id)
	}
}

func (w *ws) readFrame() (bool, byte, []byte, error) {
	h := make([]byte, 2)
	if _, err := io.ReadFull(w.rw, h); err != nil {
		return false, 0, nil, err
	}
	fin := h[0]&0x80 != 0
	op := h[0] & 0x0F
	masked := h[1]&0x80 != 0
	n := int(h[1] & 0x7F)
	if n == 126 {
		b := make([]byte, 2)
		if _, err := io.ReadFull(w.rw, b); err != nil {
			return false, 0, nil, err
		}
		n = int(binary.BigEndian.Uint16(b))
	} else if n == 127 {
		b := make([]byte, 8)
		if _, err := io.ReadFull(w.rw, b); err != nil {
			return false, 0, nil, err
		}
		n = int(binary.BigEndian.Uint64(b))
	}
	if n > 32<<20 {
		return false, 0, nil, fmt.Errorf("websocket frame too large: %d", n)
	}
	var mask []byte
	if masked {
		mask = make([]byte, 4)
		if _, err := io.ReadFull(w.rw, mask); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(w.rw, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, op, payload, nil
}

func (w *ws) writeFrame(op byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	header := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, byte(0x80|n))
	case n < 65536:
		header = append(header, 0x80|126, byte(n>>8), byte(n))
	default:
		header = append(header, 0x80|127)
		b := make([]byte, 8)
		binary.BigEndian.PutUint64(b, uint64(n))
		header = append(header, b...)
	}
	header = append(header, mask...)
	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i%4]
	}
	frame := append(header, masked...)
	_, err := w.conn.Write(frame)
	return err
}

// Call sends a CDP command and waits for its matching response.
func (w *ws) Call(method string, params any) (json.RawMessage, error) {
	return w.CallContext(context.Background(), method, params)
}

// CallContext is the cancellable form: a kill switch can interrupt a pending
// DevTools RPC instead of waiting for its 15-second timer.
func (w *ws) CallContext(ctx context.Context, method string, params any) (json.RawMessage, error) {
	w.mu.Lock()
	w.next++
	id := w.next
	ch := make(chan rpcReply, 1)
	w.pending[id] = ch
	w.mu.Unlock()

	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if err := w.writeFrame(0x1, b); err != nil {
		w.mu.Lock()
		delete(w.pending, id)
		w.mu.Unlock()
		return nil, err
	}
	select {
	case reply := <-ch:
		return reply.result, reply.err
	case <-ctx.Done():
		w.mu.Lock()
		delete(w.pending, id)
		w.mu.Unlock()
		return nil, ctx.Err()
	case <-time.After(15 * time.Second):
		w.mu.Lock()
		delete(w.pending, id)
		w.mu.Unlock()
		return nil, fmt.Errorf("cdp timeout: %s", method)
	case <-w.closed:
		return nil, fmt.Errorf("cdp connection closed during %s", method)
	}
}

func (w *ws) Close() error { return w.conn.Close() }
