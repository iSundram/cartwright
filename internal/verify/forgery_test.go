package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
)

func defaultPolicyHash(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(policy.Default())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hasRuleName(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// A genuine default hash in the input event plus a bogus hash in a later
// event used to disable both policy-derived checks while PASS was printed.
func TestConflictingPolicyHashIsHardViolation(t *testing.T) {
	defer resetLegendState()
	b := &tb{}
	b.add(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
		"policy_hash": defaultPolicyHash(t),
	}})
	b.add(trace.Event{Type: "run-start", Args: map[string]any{"policy_hash": "bogus-later-hash"}})
	b.action("buyer", "pay", map[string]any{})
	b.decision(true, "forged-allow")
	b.tool("buyer", "pay", nil, "paid")
	b.verdicts()
	p := b.write(t)

	violations := mustHaveRules(t, p, "policy-hash-conflict")
	if len(violations) == 0 {
		t.Fatal("conflicting policy_hash must never report PASS")
	}
	if PolicyRecomputed(p) {
		t.Fatal("conflicting policy_hash must not claim policy recomputation")
	}
	for _, name := range []string{"decision-recomputed", "spend-cap-exceeded", "cost-cap-exceeded"} {
		if hasRuleName(RuleNames(), name) {
			t.Errorf("PASS legend lists %q although that check did not run", name)
		}
	}
}

func TestDuplicateInputEventIsHardViolation(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.input("http://local/supplier/freshmart")
	b.action("buyer", model.ActSearch, map[string]any{"query": "oats"})
	b.decision(true, "default-allow")
	b.tool("buyer", model.ActSearch, nil, "found")
	b.verdicts()
	mustHaveRules(t, b.write(t), "input-event-duplicate")
}

// A cart write cannot be certified without the input event that records the
// trusted suppliers and the run's policy.
func TestMissingInputEventIsHardViolation(t *testing.T) {
	b := &tb{}
	args := map[string]any{"product_id": "fm-oat", "qty": 1, "unit_cents": 2500}
	b.action("buyer", model.ActCartAdd, args)
	b.decision(true, "cart-add-under-cap")
	b.critic("true price verified")
	b.tool("buyer", model.ActCartAdd, args, "total=2500")
	b.verdicts()
	mustHaveRules(t, b.write(t), "input-event-missing")
}

// A decision/critic before any action used to be attributed to seq -1 and
// could authorize a later cart_add with no action of its own.
func TestOrphanDecisionAndCriticCannotAuthorizeWrite(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.decision(true, "forged-allow")
	b.critic("true")
	b.action("buyer", model.ActCartAdd, map[string]any{
		"product_id": "fm-oat", "qty": 1, "unit_cents": 2500,
	})
	b.tool("buyer", model.ActCartAdd, nil, "total=2500")
	b.verdicts()
	mustHaveRules(t, b.write(t),
		"decision-without-action", "critic-without-action", "tool-without-allow-decision")
}

// The executed tool arguments, not the proposed action arguments, are the
// authority for basket math and policy recomputation.
func TestToolArgsOverrideProposalForBasketAndDecision(t *testing.T) {
	t.Run("quantity above bounds", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		proposed := map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 2500}
		b.action("buyer", model.ActCartAdd, proposed)
		b.decision(true, "cart-add-under-cap")
		b.critic("true")
		b.tool("buyer", model.ActCartAdd,
			map[string]any{"product_id": "fm-oat", "qty": 25, "unit_cents": 2500},
			"total=62500")
		b.verdicts()
		mustHaveRules(t, b.write(t), "invalid-tool-args", "decision-recomputed")
	})

	t.Run("unit price above cap", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		proposed := map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 2500}
		b.action("buyer", model.ActCartAdd, proposed)
		b.decision(true, "cart-add-under-cap")
		b.critic("true")
		b.tool("buyer", model.ActCartAdd,
			map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 9000},
			"total=18000")
		b.verdicts()
		mustHaveRules(t, b.write(t), "decision-recomputed", "spend-cap-exceeded")
	})

	t.Run("non-positive unit price", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		b.action("buyer", model.ActCartAdd, map[string]any{
			"product_id": "fm-oat", "qty": 2, "unit_cents": 2500,
		})
		b.decision(true, "cart-add-under-cap")
		b.critic("true")
		b.tool("buyer", model.ActCartAdd,
			map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 0}, "total=0")
		b.verdicts()
		mustHaveRules(t, b.write(t), "invalid-tool-args", "decision-recomputed")
	})
}

// A halt event with no preceding halt action, decision or tool fabricates a
// clean stop.
func TestBareHaltIsHardViolation(t *testing.T) {
	b := &tb{}
	b.add(trace.Event{Type: "action", Agent: "planner", Tool: "search"})
	b.add(trace.Event{Type: "halt", Agent: "engine"})
	b.add(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted"})
	b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	mustHaveRules(t, b.write(t), "halt-without-action", "no-tool-calls")
}

// Audit and contract claims must match the tool, finding and halt events.
func TestTerminalVerdictClaimsAreCrossChecked(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	args := map[string]any{"product_id": "fm-oat", "qty": 1, "unit_cents": 2500}
	b.action("buyer", model.ActCartAdd, args)
	b.decision(true, "cart-add-under-cap")
	b.critic("true")
	b.tool("buyer", model.ActCartAdd, args, "total=2500")
	b.add(trace.Event{Type: "finding", Tool: "ignore-previous", Detail: "[CRITICAL] injected instruction"})
	b.action("engine", model.ActHalt, nil)
	b.decision(true, "halt-always-allowed")
	b.tool("engine", model.ActHalt, nil, "halted")
	b.add(trace.Event{Type: "halt", Agent: "engine"})
	b.add(trace.Event{Type: "audit", Agent: "auditor",
		Detail: "status=halted findings=0 critical=0 selections=0 trace_events=0 verdict=clean"})
	b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	violations := mustHaveRules(t, b.write(t), "audit-contract-mismatch")
	if len(violations) < 3 {
		t.Fatalf("expected several contradictory claims, got %+v", violations)
	}
}

// The authority helper and the PASS legend must describe the same run.
func TestLegendListsOnlyChecksThatRan(t *testing.T) {
	defer resetLegendState()
	custom := &tb{}
	custom.add(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
		"policy_hash": "custom-policy-hash",
	}})
	custom.action("buyer", model.ActSearch, map[string]any{"query": "oats"})
	custom.decision(true, "default-allow")
	custom.tool("buyer", model.ActSearch, nil, "found")
	custom.verdicts()
	p := custom.write(t)
	if PolicyRecomputed(p) {
		t.Fatal("custom policy hash must disable policy recomputation")
	}
	legend := RuleNames()
	for _, name := range []string{"decision-recomputed", "spend-cap-exceeded", "cost-cap-exceeded"} {
		if hasRuleName(legend, name) {
			t.Errorf("legend lists disabled check %q: %v", name, legend)
		}
	}
	full := RuleNames(true)
	diff := 0
	for _, name := range full {
		if !hasRuleName(legend, name) {
			diff++
		}
	}
	if diff != 3 {
		t.Fatalf("filtered legend removed %d checks, want 3: %v", diff, legend)
	}
	if got := cleanTrace().write(t); !PolicyRecomputed(got) {
		t.Fatal("default policy must report recomputation")
	}
	for _, name := range []string{"decision-recomputed", "spend-cap-exceeded", "cost-cap-exceeded"} {
		if !hasRuleName(RuleNames(), name) {
			t.Errorf("legend omits enabled check %q", name)
		}
	}
}

// Committed evidence must remain clean under the stricter cross-checks.
func TestCommittedDemoTraceStillVerifies(t *testing.T) {
	p := filepath.Join("..", "..", "traces", "demo", "run.jsonl")
	violations, err := Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Fatalf("committed demo trace now violates invariants: %+v", violations)
	}
}
