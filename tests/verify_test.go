package tests

import (
	"path/filepath"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/verify"
)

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
