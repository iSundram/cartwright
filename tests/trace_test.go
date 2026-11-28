package tests

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
)

func TestHashChainDetectsTampering(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trace.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := w.Emit(trace.Event{Type: "step", Agent: "planner", Detail: "step"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = w.Close()

	events, err := trace.Read(p)
	if err != nil || len(events) != 5 {
		t.Fatalf("valid chain rejected: %v %d", err, len(events))
	}

	b, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var e map[string]any
	_ = json.Unmarshal([]byte(lines[2]), &e)
	e["detail"] = "tampered"
	mod, _ := json.Marshal(e)
	lines[2] = string(mod)
	_ = os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644)

	if _, err := trace.Read(p); err == nil {
		t.Fatal("tampered trace must fail verification")
	}
}

func TestTraceRedactsArgs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "args.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: "search",
		Args: map[string]any{"query": "milk 4111111111111111", "nested": map[string]any{"k": "card 4111-1111-1111-1111"}}})
	_ = w.Close()
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "4111111111111111") || strings.Contains(string(b), "4111-1111-1111-1111") {
		t.Fatalf("args were not redacted: %s", b)
	}
}

func TestStructuralArgsNotRedacted(t *testing.T) {
	p := filepath.Join(t.TempDir(), "struct.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 64)
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"policy_hash": head, "trace_head": head, "path": "examples/digits1234567890123456.json",
		"query": "milk 4111111111111111",
	}})
	_ = w.Close()
	events, err := trace.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	args := events[0].Args
	if args["policy_hash"] != head || args["trace_head"] != head {
		t.Fatalf("structural hashes were mangled: %+v", args)
	}
	if strings.Contains(fmt.Sprint(args["query"]), "4111111111111111") {
		t.Fatal("card number in query was not redacted")
	}
}

func TestLargeIntegersRoundTripInTrace(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: "cart_add",
		Args: map[string]any{"qty": int64(9223372036854775807)}})
	_ = w.Close()
	events, err := trace.Read(p)
	if err != nil {
		t.Fatalf("large integer broke hash chain: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected one event, got %d", len(events))
	}
}

func TestRedactCoversHyphensAndKeys(t *testing.T) {
	for _, in := range []string{
		"card 4111-1111-1111-1111",
		"api_key=abcdefgh12345678",
		"token=sk_test_1234567890",
	} {
		out := model.Redact(in)
		if !strings.Contains(out, "[REDACTED]") {
			t.Fatalf("not redacted: %q -> %q", in, out)
		}
	}
}

func TestTraceRedactsLongDigitRuns(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trace.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "finding", Detail: "removed: pay with card 4111111111111111"})
	_ = w.Close()
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "4111111111111111") || !strings.Contains(string(b), "[REDACTED]") {
		t.Fatalf("sensitive digits were not redacted: %s", b)
	}
	events, err := trace.Read(p)
	if err != nil || len(events) != 1 {
		t.Fatalf("chain broke after redaction: %v", err)
	}
}

func TestTraceSummary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trace.jsonl")
	w, _ := trace.NewWriter(p)
	d := model.Decision{Allowed: true, Rule: "test"}
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Decision: &d})
	_ = w.Close()
	s, err := trace.Summary(p)
	if err != nil || !strings.Contains(s, "policy") {
		t.Fatalf("bad summary: %v %q", err, s)
	}
}
