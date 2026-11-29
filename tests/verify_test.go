package tests

import (
	"path/filepath"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/verify"
)

func TestStrictVerifierRecomputesPolicyDecisions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lying.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	allowed := model.Decision{Allowed: true, Rule: "forged"}
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: "pay", Args: map[string]any{}})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: "pay", Decision: &allowed})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "planner", Tool: "pay"})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActHalt})
	_ = w.Close()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if v.Rule == "decision-recomputed" {
			found = true
		}
	}
	if !found {
		t.Fatal("verifier trusted a forged allow decision")
	}
}

func TestStrictVerifierRejectsSpendCapBypass(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bypass.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	d := model.Decision{Allowed: true, Rule: "cart-add-under-cap"}
	for i, total := range []string{"total=5000", "total=10000"} {
		args := map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 2500, "item_id": "i" + string(rune('1'+i))}
		_ = w.Emit(trace.Event{Type: "action", Agent: "buyer", Tool: model.ActCartAdd, Args: args})
		_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActCartAdd, Decision: &d})
		_ = w.Emit(trace.Event{Type: "critic", Agent: "critic", Tool: model.ActCartAdd, Detail: "true price verified"})
		_ = w.Emit(trace.Event{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Args: args, Result: "url=http://local/supplier/freshmart products=2 " + total})
	}
	_ = w.Emit(trace.Event{Type: "action", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActHalt, Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted steps=6 selections=2 findings=0 critical=0 trace_events=13 verdict=clean"})
	_ = w.Emit(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	_ = w.Close()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]bool{}
	for _, v := range violations {
		rules[v.Rule] = true
	}
	if !rules["spend-cap-exceeded"] || !rules["decision-recomputed"] {
		t.Fatalf("verifier certified a 10000 cent basket under an 8000 cent cap: %+v", violations)
	}
}

func TestStrictVerifierDetectsBasketTotalMismatch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mismatch.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 2500, "item_id": "item-01"}
	_ = w.Emit(trace.Event{Type: "action", Agent: "buyer", Tool: model.ActCartAdd, Args: args})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActCartAdd,
		Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap"}})
	_ = w.Emit(trace.Event{Type: "critic", Agent: "critic", Tool: model.ActCartAdd, Detail: "true approved"})
	// The world under-reports the basket even though the write was 5000 cents.
	_ = w.Emit(trace.Event{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Args: args, Result: "total=100"})
	_ = w.Emit(trace.Event{Type: "action", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActHalt,
		Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted steps=6 selections=1 findings=0 critical=0 trace_events=9 verdict=clean"})
	_ = w.Emit(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	_ = w.Close()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if v.Rule == "basket-total-mismatch" {
			found = true
		}
	}
	if !found {
		t.Fatalf("verifier trusted a basket total inconsistent with the writes: %+v", violations)
	}
}

func TestStrictVerifierRejectsFailedContract(t *testing.T) {
	p := filepath.Join(t.TempDir(), "contract-fail.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	d := model.Decision{Allowed: true, Rule: "default-allow"}
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActSearch, Decision: &d})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "scout", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "action", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActHalt, Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted steps=4 selections=0 findings=0 critical=0 trace_events=9 verdict=clean"})
	_ = w.Emit(trace.Event{Type: "contract", Agent: "auditor", Detail: "FAIL: basket exceeds the spend cap"})
	_ = w.Close()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if v.Rule == "contract-failed" {
			found = true
		}
	}
	if !found {
		t.Fatal("verifier accepted a trace whose own contract event reports FAIL")
	}
}

func TestStrictVerifierRejectsTruncatedTrace(t *testing.T) {
	p := filepath.Join(t.TempDir(), "truncated.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	d := model.Decision{Allowed: true, Rule: "default-allow"}
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActSearch, Decision: &d})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "scout", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "action", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActHalt, Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	_ = w.Close()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if v.Rule == "incomplete-trace" {
			found = true
		}
	}
	if !found {
		t.Fatal("verifier accepted a trace missing its audit and contract verdicts")
	}
}

func TestStrictVerifierRejectsActionToolMismatch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mismatch.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	d := model.Decision{Allowed: true, Rule: "default-allow"}
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActSearch, Decision: &d})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "planner", Tool: model.ActSnapshot})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActHalt})
	_ = w.Close()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if v.Rule == "action-tool-kind-match" {
			found = true
		}
	}
	if !found {
		t.Fatal("action/tool mismatch was not detected")
	}
}

func TestStrictVerifierRejectsOffDomainLookalike(t *testing.T) {
	p := filepath.Join(t.TempDir(), "forged.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	d := model.Decision{Allowed: true, Rule: "default-allow"}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActNavigate,
		Args: map[string]any{"url": "https://evil.example/local"}})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActNavigate, Decision: &d})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "planner", Tool: model.ActNavigate,
		Args: map[string]any{"url": "https://evil.example/local"}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActHalt})
	_ = w.Close()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if v.Rule == "off-domain-tool" {
			found = true
		}
	}
	if !found {
		t.Fatalf("lookalike URL passed strict verification: %+v", violations)
	}
}
