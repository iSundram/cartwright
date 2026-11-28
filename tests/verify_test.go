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
