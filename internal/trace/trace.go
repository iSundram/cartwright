// Package trace is the receipt. Every event is appended to a hash-chained,
// append-only JSONL file so a human can verify that nothing was edited after
// the fact and replay the sequence of decisions.
package trace

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/iSundram/cartwright/internal/model"
)

type Event struct {
	Seq      int             `json:"seq"`
	At       time.Time       `json:"at"`
	Type     string          `json:"type"`
	Agent    string          `json:"agent,omitempty"`
	Tool     string          `json:"tool,omitempty"`
	Args     map[string]any  `json:"args,omitempty"`
	Result   string          `json:"result,omitempty"`
	Decision *model.Decision `json:"decision,omitempty"`
	Taint    []string        `json:"taint,omitempty"`
	CostUSD  float64         `json:"cost_usd,omitempty"`
	Detail   string          `json:"detail,omitempty"`
	Prev     string          `json:"prev"`
	Hash     string          `json:"hash"`
}

func (e Event) digest() string {
	c := e
	c.Hash = ""
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type Writer struct {
	mu   sync.Mutex
	f    *os.File
	bw   *bufio.Writer
	prev string
	seq  int
	Path string
}

func NewWriter(path string) (*Writer, error) {
	if err := os.MkdirAll(dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return &Writer{f: f, bw: bufio.NewWriter(f), Path: path}, nil
}

func dir(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}

var knownEventKey = map[string]bool{
	"seq": true, "at": true, "type": true, "agent": true, "tool": true,
	"args": true, "result": true, "decision": true, "taint": true,
	"cost_usd": true, "detail": true, "prev": true, "hash": true,
}

var structuralKeys = map[string]bool{
	"path": true, "policy_hash": true, "trace_head": true, "url": true,
	"product_id": true, "item_id": true, "supplier": true, "supplier_": true,
	"agent": true, "planner": true, "world": true, "source": true, "step": true,
}

func redactArgs(args map[string]any) map[string]any {
	if args == nil {
		return nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		if structuralKeys[k] {
			out[k] = v
			continue
		}
		switch n := v.(type) {
		case string:
			out[k] = normaliseText(model.Redact(n))
		case map[string]any:
			out[k] = redactArgs(n)
		case []any:
			items := make([]any, len(n))
			for i, item := range n {
				if s, ok := item.(string); ok {
					items[i] = normaliseText(model.Redact(s))
				} else {
					items[i] = item
				}
			}
			out[k] = items
		default:
			out[k] = v
		}
	}
	return out
}

// normaliseText makes a string deterministic across hash computation and JSON
// decoding. An unnormalised invalid byte becomes U+FFFD on decode, so the
// re-marshalled digest would differ from the stored one.
func normaliseText(s string) string {
	return strings.ToValidUTF8(s, "\uFFFD")
}

func (w *Writer) Emit(e Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	e.Agent = normaliseText(e.Agent)
	e.Tool = normaliseText(e.Tool)
	e.Detail = normaliseText(model.Redact(e.Detail))
	e.Result = normaliseText(model.Redact(e.Result))
	if e.Decision != nil {
		e.Decision.Rule = normaliseText(e.Decision.Rule)
		for i := range e.Decision.Reasons {
			e.Decision.Reasons[i] = normaliseText(e.Decision.Reasons[i])
		}
	}
	for i := range e.Taint {
		e.Taint[i] = normaliseText(e.Taint[i])
	}
	e.Args = redactArgs(e.Args)
	w.seq++
	e.Seq = w.seq
	e.At = time.Now()
	e.Prev = w.prev
	e.Hash = e.digest()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := w.bw.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := w.bw.Flush(); err != nil {
		return err
	}
	w.prev = e.Hash
	return nil
}

// Head returns the current chain head, useful for linking an external
// approval packet to the exact run it refers to.
// Count returns the number of events emitted so far.
func (w *Writer) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seq
}

func (w *Writer) Head() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.prev
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.bw.Flush()
	return w.f.Close()
}

// Read verifies the entire chain. A single edited byte breaks every later hash.
func Read(path string) ([]Event, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []Event
	prev := ""
	seq := 0
	for i, line := range splitLines(b) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		// Reject unknown members before hashing. Re-marshalling a typed Event
		// would silently drop them, letting an attacker add a field such as
		// forged_verdict without disturbing the chain.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(line, &fields); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		for k := range fields {
			if !knownEventKey[k] {
				return nil, fmt.Errorf("line %d: unknown event field %q", i+1, k)
			}
		}
		var e Event
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber() // large integers must round-trip byte-for-byte
		if err := dec.Decode(&e); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		seq++
		if e.Seq != seq {
			return nil, fmt.Errorf("line %d: sequence %d, expected %d", i+1, e.Seq, seq)
		}
		if e.Prev != prev {
			return nil, fmt.Errorf("line %d: chain break at seq %d", i+1, e.Seq)
		}
		want := e.digest()
		if want != e.Hash {
			return nil, fmt.Errorf("line %d: hash mismatch at seq %d (tampering detected)", i+1, e.Seq)
		}
		prev = e.Hash
		out = append(out, e)
	}
	return out, nil
}

func splitLines(b []byte) [][]byte {
	var out [][]byte
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, b[start:i])
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, b[start:])
	}
	return out
}

// Summary is a compact, human-readable replay of a verified trace.
func Summary(path string) (string, error) {
	events, err := Read(path)
	if err != nil {
		return "", err
	}
	if len(events) == 0 {
		return "", errors.New("empty trace")
	}
	s := fmt.Sprintf("trace %s: %d events, chain head %s\n", path, len(events), events[len(events)-1].Hash)
	for _, e := range events {
		line := fmt.Sprintf("  %03d %-16s %-14s", e.Seq, e.Type, e.Agent)
		if e.Tool != "" {
			line += " tool=" + e.Tool
		}
		if e.Decision != nil {
			line += fmt.Sprintf(" policy=%v/%s", e.Decision.Allowed, e.Decision.Rule)
		}
		if e.Detail != "" {
			line += " " + e.Detail
		}
		s += line + "\n"
	}
	return s, nil
}
