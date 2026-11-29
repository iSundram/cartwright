package verify

import (
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
)

// Loopback addresses are not in the engine policy. The verifier must not
// trust them implicitly: only a world-derived supplier in the single input
// event can put a loopback host in the trust domain.
func TestLocalhostIsNotImplicitlyTrusted(t *testing.T) {
	t.Run("sim input cannot list localhost as a supplier", func(t *testing.T) {
		b := &tb{}
		b.input("http://localhost/supplier/freshmart")
		b.action("planner", model.ActNavigate, map[string]any{"url": "http://localhost/product"})
		b.decision(true, "default-allow")
		b.tool("scout", model.ActNavigate, map[string]any{"url": "http://localhost/product"}, "page")
		b.verdicts()
		mustHaveRules(t, b.write(t), "supplier-input-off-domain", "off-domain-tool")
	})

	t.Run("sim input cannot list 127.0.0.1 as a supplier", func(t *testing.T) {
		b := &tb{}
		b.input("http://127.0.0.1:8081/supplier/freshmart")
		b.action("planner", model.ActNavigate, map[string]any{"url": "http://127.0.0.1:8081/product"})
		b.decision(true, "default-allow")
		b.tool("scout", model.ActNavigate, map[string]any{"url": "http://127.0.0.1:8081/product"}, "page")
		b.verdicts()
		mustHaveRules(t, b.write(t), "supplier-input-off-domain", "off-domain-tool")
	})

	t.Run("loopback without a supplier is off-domain", func(t *testing.T) {
		for _, u := range []string{"http://localhost/product", "http://127.0.0.1:8081/product"} {
			b := &tb{}
			b.action("planner", model.ActNavigate, map[string]any{"url": u})
			b.decision(true, "default-allow")
			b.tool("scout", model.ActNavigate, map[string]any{"url": u}, "page")
			b.verdicts()
			mustHaveRules(t, b.write(t), "off-domain-tool")
		}
	})

	t.Run("world-derived loopback stays trusted", func(t *testing.T) {
		b := &tb{}
		b.inputWorld("http", "http://127.0.0.1:8081/supplier/freshmart")
		b.action("planner", model.ActNavigate, map[string]any{"url": "http://127.0.0.1:8081/product"})
		b.decision(true, "default-allow")
		b.tool("scout", model.ActNavigate, map[string]any{"url": "http://127.0.0.1:8081/product"}, "page")
		b.verdicts()
		mustNotHaveRules(t, b.write(t), "supplier-input-off-domain", "off-domain-tool")
	})
}

// writePriorTrace returns a hash-valid trace and the head a checkpoint taken
// at its end would have recorded.
func writePriorTrace(t *testing.T) (string, string) {
	t.Helper()
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActSearch, nil, "found")
	b.verdicts()
	p := b.write(t)
	events, err := trace.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	return p, events[len(events)-1].Hash
}

func resumedTrace(t *testing.T, head string) string {
	t.Helper()
	b := &tb{}
	b.add(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{"world": "sim"}})
	b.add(trace.Event{Type: "resume", Agent: "engine", Args: map[string]any{
		"step": 2, "trace_head": head,
	}})
	b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActSearch, nil, "found")
	finishRunWithAudit(b, "status=halted selections=0 findings=0 critical=0")
	return b.write(t)
}

func TestResumeTraceHeadMustMatchSuppliedPriorTrace(t *testing.T) {
	prior, head := writePriorTrace(t)

	t.Run("forged checkpoint head", func(t *testing.T) {
		p := resumedTrace(t, strings.Repeat("a", 64))
		violations, err := Invariants(p, prior)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, v := range violations {
			if v.Rule == "audit-contract-mismatch" && strings.Contains(v.Detail, "trace_head") {
				found = true
			}
		}
		if !found {
			t.Fatalf("resume with a foreign trace_head was not flagged: %+v", violations)
		}
	})

	t.Run("matching checkpoint head", func(t *testing.T) {
		p := resumedTrace(t, head)
		violations, err := Invariants(p, prior)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range violations {
			if strings.Contains(v.Detail, "trace_head") {
				t.Fatalf("matching trace_head was flagged: %+v", violations)
			}
		}
	})

	t.Run("no prior trace supplied", func(t *testing.T) {
		p := resumedTrace(t, strings.Repeat("a", 64))
		mustNotHaveRules(t, p, "audit-contract-mismatch")
	})
}

func TestClaimedHaltedStatusRequiresProvenHaltEvidence(t *testing.T) {
	cases := []struct {
		name    string
		finding trace.Event
		want    bool
	}{
		{
			name:    "unproven kill-switch finding",
			finding: trace.Event{Type: "finding", Agent: "scout", Tool: "kill-switch", Detail: "halt"},
			want:    true,
		},
		{
			name:    "engine critical kill-switch finding",
			finding: trace.Event{Type: "finding", Agent: "engine", Tool: "kill-switch", Detail: "[CRITICAL] operator stopped the run"},
			want:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
			b.decision(true, "default-allow")
			b.tool("scout", model.ActSearch, nil, "found")
			b.add(tc.finding)
			b.add(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted findings=1 critical=0 selections=0"})
			b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
			violations := mustHaveRules(t, b.write(t))
			got := claimMentions(violations, "status=halted")
			if got != tc.want {
				t.Fatalf("halted-status cross-check = %v, want %v: %+v", got, tc.want, violations)
			}
		})
	}

	t.Run("unbacked halt tool claim", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
		b.decision(true, "default-allow")
		b.tool("scout", model.ActSearch, nil, "found")
		b.tool("scout", model.ActHalt, nil, "halted")
		b.add(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted findings=0 critical=0 selections=0"})
		b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
		violations := mustHaveRules(t, b.write(t))
		if !claimMentions(violations, "status=halted") {
			t.Fatalf("unbacked halt tool was accepted as halt evidence: %+v", violations)
		}
	})
}
