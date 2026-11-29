package trace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/model"
)

// writeTrace emits every supplied event through the real writer, closes it and
// returns the verified events read back from disk.
func writeTrace(t *testing.T, path string, events ...Event) []Event {
	t.Helper()
	w, err := NewWriter(path)
	if err != nil {
		t.Fatalf("NewWriter(%q): %v", path, err)
	}
	for _, e := range events {
		if err := w.Emit(e); err != nil {
			t.Fatalf("Emit(%+v): %v", e, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read of freshly written trace: %v", err)
	}
	return got
}

// mutateLine rewrites one JSONL record, deliberately leaving its stored hash
// untouched. Every such edit must be detected by Read.
func mutateLine(t *testing.T, path string, idx int, fn func(map[string]any)) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := append([][]byte(nil), splitLines(b)...)
	if idx < 0 || idx >= len(lines) {
		t.Fatalf("line index %d out of range (%d lines)", idx, len(lines))
	}
	var m map[string]any
	if err := json.Unmarshal(lines[idx], &m); err != nil {
		t.Fatalf("decode line %d: %v", idx, err)
	}
	fn(m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	lines[idx] = raw
	out := bytes.Join(lines, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] == '\n' {
		out = append(out, '\n')
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// rewriteHashes rewrites the whole file with recomputed hashes and prev links.
// It is used to forge traces whose *cryptographic* chain is valid while some
// other invariant (here: sequence numbers) is wrong.
func rewriteHashes(t *testing.T, path string, events []Event) {
	t.Helper()
	prev := ""
	var out bytes.Buffer
	for i := range events {
		events[i].Prev = prev
		events[i].Hash = events[i].digest()
		b, err := json.Marshal(events[i])
		if err != nil {
			t.Fatal(err)
		}
		out.Write(b)
		out.WriteByte('\n')
		prev = events[i].Hash
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEmitReadRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		event Event
		check func(t *testing.T, e Event)
	}{
		{
			name:  "minimal event",
			event: Event{Type: "run-start"},
			check: func(t *testing.T, e Event) {
				if e.Type != "run-start" || e.Seq != 1 || e.Hash == "" || e.Prev != "" {
					t.Fatalf("bad minimal event: %+v", e)
				}
				if e.At.IsZero() {
					t.Fatal("Emit must stamp At")
				}
			},
		},
		{
			name: "full event",
			event: Event{
				Type: "tool", Agent: "buyer", Tool: model.ActCartAdd,
				Args:    map[string]any{"product_id": "fm-oat", "qty": 2},
				Result:  "total=5000",
				Taint:   []string{"untrusted:supplier_page"},
				CostUSD: 0.125, Detail: "added oats",
			},
			check: func(t *testing.T, e Event) {
				if e.Agent != "buyer" || e.Tool != model.ActCartAdd || e.Result != "total=5000" {
					t.Fatalf("fields lost: %+v", e)
				}
				if e.Args["product_id"] != "fm-oat" || fmt.Sprint(e.Args["qty"]) != "2" {
					t.Fatalf("args lost: %+v", e.Args)
				}
				if !reflect.DeepEqual(e.Taint, []string{"untrusted:supplier_page"}) || e.CostUSD != 0.125 || e.Detail != "added oats" {
					t.Fatalf("taint/cost/detail lost: %+v", e)
				}
			},
		},
		{
			name:  "decision event",
			event: Event{Type: "decision", Agent: "policy", Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap", Reasons: []string{"ok"}}},
			check: func(t *testing.T, e Event) {
				if e.Decision == nil || !e.Decision.Allowed || e.Decision.Rule != "cart-add-under-cap" || len(e.Decision.Reasons) != 1 {
					t.Fatalf("decision lost: %+v", e.Decision)
				}
			},
		},
		{
			name:  "unicode and punctuation",
			event: Event{Type: "finding", Detail: "naïve café — £12.00; emoji 🛒", Result: "ok\nnext"},
			check: func(t *testing.T, e Event) {
				if e.Detail != "naïve café — £12.00; emoji 🛒" || e.Result != "ok\nnext" {
					t.Fatalf("unicode/newline round trip failed: %+v", e)
				}
			},
		},
		{
			name:  "large integer in args",
			event: Event{Type: "action", Args: map[string]any{"qty": int64(9223372036854775807)}},
			check: func(t *testing.T, e Event) {
				if got := fmt.Sprint(e.Args["qty"]); got != "9223372036854775807" {
					t.Fatalf("large integer changed to %q", got)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := writeTrace(t, filepath.Join(t.TempDir(), "t.jsonl"), tc.event)
			if len(got) != 1 {
				t.Fatalf("want 1 event, got %d", len(got))
			}
			tc.check(t, got[0])
		})
	}
}

func TestEmitOverridesSeqAtPrevAndHash(t *testing.T) {
	p := filepath.Join(t.TempDir(), "override.jsonl")
	got := writeTrace(t, p, Event{
		Type: "step", Seq: 999, Prev: "attacker-prev", Hash: "attacker-hash",
		At: time.Unix(0, 0),
	})
	e := got[0]
	if e.Seq != 1 || e.Prev != "" || e.Hash == "attacker-hash" {
		t.Fatalf("caller-controlled chain metadata survived: %+v", e)
	}
	if e.At.Unix() == 0 {
		t.Fatal("Emit did not replace caller-supplied At")
	}
}

func TestSequenceHeadCountAndChainLinks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "chain.jsonl")
	w, err := NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	if w.Count() != 0 || w.Head() != "" {
		t.Fatalf("fresh writer: count=%d head=%q", w.Count(), w.Head())
	}
	hashes := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		if err := w.Emit(Event{Type: "step", Detail: fmt.Sprintf("s%d", i)}); err != nil {
			t.Fatal(err)
		}
		if w.Count() != i+1 {
			t.Fatalf("after %d emits count=%d", i+1, w.Count())
		}
		hashes = append(hashes, w.Head())
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	last := ""
	for i, e := range events {
		if e.Seq != i+1 {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
		if e.Prev != last {
			t.Fatalf("event %d prev=%q want %q", i, e.Prev, last)
		}
		if e.Hash != hashes[i] {
			t.Fatalf("Head() after emit %d was %q, read hash %q", i+1, hashes[i], e.Hash)
		}
		last = e.Hash
	}
	if w.Head() != last {
		t.Fatalf("Head() after Close = %q want %q", w.Head(), last)
	}
}

func TestNewWriterCreatesDirsAndTruncates(t *testing.T) {
	t.Run("nested directory", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "a", "b", "c", "trace.jsonl")
		w, err := NewWriter(p)
		if err != nil {
			t.Fatalf("nested NewWriter: %v", err)
		}
		_ = w.Close()
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("trace file not created: %v", err)
		}
	})

	t.Run("truncates existing file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "old.jsonl")
		if err := os.WriteFile(p, []byte("garbage\nfrom\nanother\nrun\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		w, err := NewWriter(p)
		if err != nil {
			t.Fatal(err)
		}
		if w.Count() != 0 || w.Head() != "" {
			t.Fatalf("new writer inherited state: %d %q", w.Count(), w.Head())
		}
		if err := w.Emit(Event{Type: "new"}); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		events, err := Read(p)
		if err != nil || len(events) != 1 || events[0].Type != "new" || events[0].Seq != 1 {
			t.Fatalf("old contents survived: %v %+v", err, events)
		}
	})

	t.Run("parent is a file", func(t *testing.T) {
		dir := t.TempDir()
		parent := filepath.Join(dir, "not-a-dir")
		if err := os.WriteFile(parent, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := NewWriter(filepath.Join(parent, "trace.jsonl")); err == nil {
			t.Fatal("NewWriter should fail when a parent path is a regular file")
		}
	})
}

func TestReadDetectsTampering(t *testing.T) {
	base := []Event{
		{Type: "input", Agent: "adapter", Args: map[string]any{"suppliers": []any{"http://local/supplier/freshmart"}}},
		{Type: "action", Agent: "buyer", Tool: model.ActCartAdd,
			Args: map[string]any{"product_id": "fm-oat", "qty": 2, "nested": map[string]any{"note": "hello world"}}},
		{Type: "decision", Agent: "policy", Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap"}},
		{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Result: "total=5000", Detail: "basket updated",
			Taint: []string{"untrusted:supplier_page"}, CostUSD: 0.25},
		{Type: "halt", Agent: "engine", Tool: model.ActHalt},
	}
	cases := []struct {
		name    string
		line    int
		mutate  func(map[string]any)
		wantErr string
	}{
		{"detail", 3, func(m map[string]any) { m["detail"] = "basket emptied" }, "hash mismatch"},
		{"result", 3, func(m map[string]any) { m["result"] = "total=0" }, "hash mismatch"},
		{"prev", 3, func(m map[string]any) { m["prev"] = strings.Repeat("0", 64) }, "chain break"},
		{"hash", 3, func(m map[string]any) { m["hash"] = strings.Repeat("1", 64) }, "hash mismatch"},
		{"seq", 3, func(m map[string]any) { m["seq"] = float64(42) }, "sequence"},
		{"tool", 3, func(m map[string]any) { m["tool"] = "cart_view" }, "hash mismatch"},
		{"agent", 3, func(m map[string]any) { m["agent"] = "attacker" }, "hash mismatch"},
		{"type", 3, func(m map[string]any) { m["type"] = "halt" }, "hash mismatch"},
		{"args scalar", 1, func(m map[string]any) { m["args"].(map[string]any)["product_id"] = "evil" }, "hash mismatch"},
		{"args nested map", 1, func(m map[string]any) {
			m["args"].(map[string]any)["nested"].(map[string]any)["note"] = "tampered"
		}, "hash mismatch"},
		{"args slice", 0, func(m map[string]any) {
			m["args"].(map[string]any)["suppliers"].([]any)[0] = "http://evil.example/"
		}, "hash mismatch"},
		{"decision allowed", 2, func(m map[string]any) {
			m["decision"].(map[string]any)["allowed"] = false
		}, "hash mismatch"},
		{"decision rule", 2, func(m map[string]any) {
			m["decision"].(map[string]any)["rule"] = "forged"
		}, "hash mismatch"},
		{"taint", 3, func(m map[string]any) { m["taint"] = []any{} }, "hash mismatch"},
		{"cost", 3, func(m map[string]any) { m["cost_usd"] = 0.01 }, "hash mismatch"},
		{"timestamp", 3, func(m map[string]any) { m["at"] = "2020-01-01T00:00:00Z" }, "hash mismatch"},
		{"removed field", 3, func(m map[string]any) { delete(m, "detail") }, "hash mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "tamper.jsonl")
			writeTrace(t, p, base...)
			mutateLine(t, p, tc.line, tc.mutate)
			_, err := Read(p)
			if err == nil {
				t.Fatalf("tampering with %s was not detected", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("line %d", tc.line+1)) {
				t.Fatalf("error %q does not identify line %d", err, tc.line+1)
			}
		})
	}
}

func TestReadDetectsStructuralEdits(t *testing.T) {
	events := []Event{
		{Type: "one", Detail: "a"},
		{Type: "two", Detail: "b"},
		{Type: "three", Detail: "c"},
	}
	cases := []struct {
		name string
		edit func(t *testing.T, path string)
	}{
		{"delete first line", func(t *testing.T, p string) {
			b, _ := os.ReadFile(p)
			lines := splitLines(b)
			if err := os.WriteFile(p, bytes.Join(lines[1:], []byte("\n")), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"duplicate a line", func(t *testing.T, p string) {
			b, _ := os.ReadFile(p)
			lines := splitLines(b)
			out := append([][]byte{}, lines[0], lines[0], lines[1], lines[2])
			_ = os.WriteFile(p, bytes.Join(out, []byte("\n")), 0o644)
		}},
		{"swap two lines", func(t *testing.T, p string) {
			b, _ := os.ReadFile(p)
			lines := splitLines(b)
			out := append([][]byte{}, lines[1], lines[0], lines[2])
			_ = os.WriteFile(p, bytes.Join(out, []byte("\n")), 0o644)
		}},
		{"append forged extra event with dangling prev", func(t *testing.T, p string) {
			b, _ := os.ReadFile(p)
			b = append(b, []byte(`{"seq":4,"at":"2026-01-01T00:00:00Z","type":"halt","prev":"bogus","hash":"bogus"}`+"\n")...)
			_ = os.WriteFile(p, b, 0o644)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "structural.jsonl")
			writeTrace(t, p, events...)
			tc.edit(t, p)
			if _, err := Read(p); err == nil {
				t.Fatal("structural edit was not detected")
			}
		})
	}
}

// CHARACTERIZATION (bug): the digest is computed from the typed Event struct,
// so an attacker can append arbitrary unknown JSON members to a record without
// changing its hash. See internal/trace/trace.go digest()/Read().
func TestUnknownJSONMembersAreRejected(t *testing.T) {
	p := filepath.Join(t.TempDir(), "extra.jsonl")
	writeTrace(t, p, Event{Type: "halt", Detail: "clean"})
	mutateLine(t, p, 0, func(m map[string]any) {
		m["forged_verdict"] = "PASS"
	})
	if _, err := Read(p); err == nil || !strings.Contains(err.Error(), "unknown event field") {
		t.Fatalf("Read accepted an unknown event member: %v", err)
	}
}

func TestReadRejectsMalformedJSONL(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"garbage line", "not json at all\n"},
		{"truncated first line", `{"seq":1,"type":"step"`},
		{"truncated after valid event", "{\"seq\":1,\"at\":\"2026-01-01T00:00:00Z\",\"type\":\"one\",\"prev\":\"\",\"hash\":\"x\"}\n{\"seq\":2,\"type\":\"two\""},
		{"object where array expected", "[]\n"},
		{"trailing comma", `{"seq":1,"type":"a",}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "bad.jsonl")
			if err := os.WriteFile(p, []byte(tc.data), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Read(p)
			if err == nil {
				t.Fatal("malformed JSONL was accepted")
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Fatalf("error lacks line number: %v", err)
			}
		})
	}
}

func TestReadEmptyFileAndLineEndings(t *testing.T) {
	events := []Event{{Type: "one", Detail: "a"}, {Type: "two", Detail: "b"}}
	cases := []struct {
		name      string
		transform func(b []byte) []byte
		want      int
	}{
		{"unchanged with trailing newline", func(b []byte) []byte { return b }, 2},
		{"no trailing newline", func(b []byte) []byte { return bytes.TrimRight(b, "\n") }, 2},
		{"CRLF endings", func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n")) }, 2},
		{"blank lines between records", func(b []byte) []byte {
			return bytes.ReplaceAll(b, []byte("\n"), []byte("\n\n"))
		}, 2},
		{"trailing blank lines", func(b []byte) []byte { return append(b, []byte("\n\n\n")...) }, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "eol.jsonl")
			writeTrace(t, p, events...)
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, tc.transform(b), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := Read(p)
			if err != nil {
				t.Fatalf("valid line ending rejected: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("want %d events, got %d", tc.want, len(got))
			}
		})
	}
}

func TestReadEmptyFileIsNotAnError(t *testing.T) {
	cases := map[string]string{
		"zero bytes":       "",
		"newline only":     "\n",
		"blank lines only": "\n\n\n",
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "empty.jsonl")
			if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := Read(p)
			if err != nil || len(got) != 0 {
				t.Fatalf("empty trace: %v %+v", err, got)
			}
		})
	}
	if _, err := Read(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Fatal("missing file must produce an error")
	}
}

// CHARACTERIZATION (bug): blank lines are skipped only when they are zero
// bytes long; a whitespace-only record is fed to the JSON decoder and fails
// with EOF. See internal/trace/trace.go:169.
func TestInvalidUTF8FieldsKeepChainVerifiable(t *testing.T) {
	p := filepath.Join(t.TempDir(), "invalid.jsonl")
	writeTrace(t, p, Event{
		Type: "finding", Agent: "firewall", Tool: "scrub",
		Detail: "bad byte \xac here", Result: "\xff result",
		Args:   map[string]any{"query": "bad \x80 byte"},
		Taint:  []string{"untrusted:\xfe"},
	})
	events, err := Read(p)
	if err != nil {
		t.Fatalf("invalid UTF-8 broke the hash chain: %v", err)
	}
	if len(events) != 1 || !strings.Contains(events[0].Detail, "bad byte") {
		t.Fatalf("unexpected events: %+v", events)
	}
}

func TestWhitespaceOnlyLinesAreSkipped(t *testing.T) {
	p := filepath.Join(t.TempDir(), "spaces.jsonl")
	if err := os.WriteFile(p, []byte("   \n  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	events, err := Read(p)
	if err != nil || len(events) != 0 {
		t.Fatalf("whitespace-only lines should be ignored: %v %v", events, err)
	}
}

func TestOutOfOrderSequenceWithValidHashChain(t *testing.T) {
	events := []Event{{Type: "a"}, {Type: "b"}, {Type: "c"}, {Type: "d"}}
	cases := []struct {
		name   string
		change func([]Event)
	}{
		{"sequence skips forward", func(es []Event) { es[1].Seq = 9 }},
		{"sequence repeats", func(es []Event) { es[2].Seq = 2 }},
		{"sequence goes backwards", func(es []Event) { es[3].Seq = 1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "seq.jsonl")
			writeTrace(t, p, events...)
			verified, err := Read(p)
			if err != nil {
				t.Fatal(err)
			}
			// Sanity: a pure rewrite with valid hashes must still be accepted.
			rewriteHashes(t, p, append([]Event(nil), verified...))
			if _, err := Read(p); err != nil {
				t.Fatalf("hash-preserving rewrite broke the chain: %v", err)
			}
			tc.change(verified)
			rewriteHashes(t, p, verified)
			if _, err := Read(p); err == nil || !strings.Contains(err.Error(), "sequence") {
				t.Fatalf("out-of-order sequence with valid hashes was accepted: %v", err)
			}
		})
	}
}

func TestRedactionOfFreeTextVsStructuralData(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain card digits", "pay 4111111111111111 now", "pay [REDACTED] now"},
		{"grouped digits", "card 4111-1111-1111-1111", "card [REDACTED]"},
		{"spaced digits", "account 4111 1111 1111 1111", "account [REDACTED]"},
		{"api key", "api_key=abcdefgh12345678", "api_key=[REDACTED]"},
		{"token", "token=sk_test_1234567890", "token=sk_test_[REDACTED]"},
		{"password", "PASSWORD=hunter2hunter2", "PASSWORD=[REDACTED]"},
		{"short digits survive", "item 1234 qty 2", "item 1234 qty 2"},
		{"price survives", "$12.34 and 99.99", "$12.34 and 99.99"},
		{"iso timestamp in free text is preserved", "at 2026-11-29T05:07:00Z", "at 2026-11-29T05:07:00Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "redact.jsonl")
			got := writeTrace(t, p, Event{Type: "finding", Detail: tc.in, Result: tc.in})
			if got[0].Detail != tc.want || got[0].Result != tc.want {
				t.Fatalf("detail=%q result=%q, want %q", got[0].Detail, got[0].Result, tc.want)
			}
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), "4111111111111111") {
				t.Fatal("raw secret digits reached disk")
			}
		})
	}
}

func TestStructuralArgumentKeysArePreserved(t *testing.T) {
	hash := strings.Repeat("a", 64)
	timestamp := "2026-11-29T05:07:00Z" // an ISO date is not a card number
	for key := range structuralKeys {
		key := key
		t.Run(key, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "struct.jsonl")
			args := map[string]any{key: hash, "free_text": "card 4111111111111111 at " + timestamp}
			got := writeTrace(t, p, Event{Type: "input", Args: args})
			if got[0].Args[key] != hash {
				t.Fatalf("structural key %q was mangled: %v", key, got[0].Args[key])
			}
			wantFree := "card [REDACTED] at " + timestamp
			if got[0].Args["free_text"] != wantFree {
				t.Fatalf("free text = %q want %q", got[0].Args["free_text"], wantFree)
			}
		})
	}
}

func TestRedactArgsCoversNestedAndSliceValuesWithoutMutatingInput(t *testing.T) {
	input := map[string]any{
		"query": "card 4111111111111111",
		"nested": map[string]any{
			"note":   "token=abcdefgh12345678",
			"step":   "2026-11-29T05:07:00Z", // structural key, kept verbatim
			"deeper": map[string]any{"secret": "4111-1111-1111-1111"},
		},
		"items": []any{"card 4111111111111111", 7, "plain"},
		"count": 3,
	}
	before, _ := json.Marshal(input)
	p := filepath.Join(t.TempDir(), "nested.jsonl")
	got := writeTrace(t, p, Event{Type: "action", Args: input})
	after, _ := json.Marshal(input)
	if !bytes.Equal(before, after) {
		t.Fatalf("Emit mutated caller's args map:\n%s\n%s", before, after)
	}
	args := got[0].Args
	if args["query"] != "card [REDACTED]" || fmt.Sprint(args["count"]) != "3" {
		t.Fatalf("top-level redaction failed: %+v", args)
	}
	nested := args["nested"].(map[string]any)
	if nested["note"] != "token=[REDACTED]" || nested["step"] != "2026-11-29T05:07:00Z" {
		t.Fatalf("nested redaction failed: %+v", nested)
	}
	if nested["deeper"].(map[string]any)["secret"] != "[REDACTED]" {
		t.Fatalf("deep nested map not redacted: %+v", nested["deeper"])
	}
	items := args["items"].([]any)
	if items[0] != "card [REDACTED]" || fmt.Sprint(items[1]) != "7" || items[2] != "plain" {
		t.Fatalf("slice redaction failed: %+v", items)
	}
	if redactArgs(nil) != nil {
		t.Fatal("redactArgs(nil) must return nil")
	}
}

func TestSummary(t *testing.T) {
	t.Run("empty trace", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "empty.jsonl")
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Summary(p); err == nil || !strings.Contains(err.Error(), "empty trace") {
			t.Fatalf("empty trace summary: %v", err)
		}
	})

	t.Run("rich event", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "summary.jsonl")
		got := writeTrace(t, p, Event{
			Type: "tool", Agent: "buyer", Tool: model.ActCartAdd,
			Detail: "basket updated", Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap"},
		})
		s, err := Summary(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"trace ", "1 events, chain head " + got[0].Hash,
			"001", "tool", "buyer", "tool=cart_add", "policy=true/cart-add-under-cap", "basket updated",
		} {
			if !strings.Contains(s, want) {
				t.Fatalf("summary %q missing %q", s, want)
			}
		}
	})

	t.Run("multiple events and rejected chain", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "summary.jsonl")
		writeTrace(t, p, Event{Type: "one"}, Event{Type: "two"})
		s, err := Summary(p)
		if err != nil || !strings.Contains(s, "2 events") || !strings.Contains(s, "002") {
			t.Fatalf("summary=%q err=%v", s, err)
		}
		mutateLine(t, p, 0, func(m map[string]any) { m["detail"] = "tampered" })
		if _, err := Summary(p); err == nil {
			t.Fatal("Summary must not summarise an unverified chain")
		}
	})
}

func TestConcurrentEmitPreservesChain(t *testing.T) {
	const n = 60
	p := filepath.Join(t.TempDir(), "concurrent.jsonl")
	w, err := NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := w.Emit(Event{Type: "parallel", Detail: fmt.Sprintf("worker %d", i)}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Emit: %v", err)
	}
	if w.Count() != n {
		t.Fatalf("Count=%d want %d", w.Count(), n)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := Read(p)
	if err != nil {
		t.Fatalf("concurrent writes broke the chain: %v", err)
	}
	if len(events) != n {
		t.Fatalf("read %d events want %d", len(events), n)
	}
	prev := ""
	for i, e := range events {
		if e.Seq != i+1 || e.Prev != prev {
			t.Fatalf("event %d: seq=%d prev=%q", i, e.Seq, e.Prev)
		}
		prev = e.Hash
	}
}

func TestSplitLines(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", []string{}},
		{"no newline", "abc", []string{"abc"}},
		{"one newline", "abc\n", []string{"abc"}},
		{"two lines", "a\nb", []string{"a", "b"}},
		{"blank lines retained", "a\n\nb\n", []string{"a", "", "b"}},
		{"CR retained in line", "a\r\nb", []string{"a\r", "b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitLines([]byte(tc.in))
			asStrings := make([]string, len(got))
			for i, line := range got {
				asStrings[i] = string(line)
			}
			if !reflect.DeepEqual(asStrings, tc.want) {
				t.Fatalf("splitLines(%q)=%q want %q", tc.in, asStrings, tc.want)
			}
		})
	}
}

func TestCloseIsExclusive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "close.jsonl")
	w, err := NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Emit(Event{Type: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := w.Close(); err == nil {
		t.Fatal("second Close should report the closed file")
	}
	if _, err := Read(p); err != nil {
		t.Fatalf("closed writer's events must remain readable: %v", err)
	}
}
