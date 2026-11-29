package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
)

func TestReplayDigestDistinguishesOutcomes(t *testing.T) {
	makeTrace := func(allowed bool, rule string) string {
		p := filepath.Join(t.TempDir(), "run.jsonl")
		w, err := trace.NewWriter(p)
		if err != nil {
			t.Fatal(err)
		}
		_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActCartAdd})
		d := model.Decision{Allowed: allowed, Rule: rule}
		_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActCartAdd, Decision: &d})
		_ = w.Emit(trace.Event{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Result: "total=100"})
		_ = w.Close()
		return p
	}
	a := makeTrace(true, "cart-add-under-cap")
	b := makeTrace(false, "unit-price-cap")
	eventsA, _ := trace.Read(a)
	eventsB, _ := trace.Read(b)
	digest := func(events []trace.Event) string {
		var s strings.Builder
		for _, e := range events {
			if e.Type == "decision" && e.Decision != nil {
				s.WriteString(e.Decision.Rule)
			}
		}
		return s.String()
	}
	if digest(eventsA) == digest(eventsB) {
		t.Fatal("decision rule differences collapsed in digest helper")
	}
}

func TestTraceRecordsReplayConfiguration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "run.jsonl")
	w, _ := trace.NewWriter(p)
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"path": "examples/weekly_shop.txt", "world": "http", "policy_hash": "abc",
	}})
	_ = w.Close()
	events, err := trace.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if events[0].Args["world"] != "http" || events[0].Args["policy_hash"] != "abc" {
		t.Fatalf("trace does not record replay configuration: %+v", events[0].Args)
	}
}
