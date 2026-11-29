package verify

import (
	"fmt"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
)

// finishRunWithAudit closes a trace with a real halt action, allow decision,
// halt tool and halt event, so only the claim under test can be at fault.
func finishRunWithAudit(b *tb, auditDetail string) {
	b.action("engine", model.ActHalt, nil)
	b.decision(true, "halt-always-allowed")
	b.tool("engine", model.ActHalt, nil, "halted")
	b.add(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	b.add(trace.Event{Type: "audit", Agent: "auditor", Detail: auditDetail})
	b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
}

func finishRun(b *tb, selections, findings, critical int) {
	finishRunWithAudit(b, fmt.Sprintf("status=halted selections=%d findings=%d critical=%d",
		selections, findings, critical))
}

func rulesWithSeq(p string, rule string, t *testing.T) []int {
	t.Helper()
	violations, err := Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int
	for _, v := range violations {
		if v.Rule == rule {
			seqs = append(seqs, v.Seq)
		}
	}
	return seqs
}

// Defect 1: the cap was only checked when the world happened to print a
// total=. The executed write amounts must be accumulated unconditionally.
func TestCumulativeCapCountsExecutedWritesEvenWithoutReceiptTotal(t *testing.T) {
	for _, tc := range []struct {
		name         string
		second       string
		wantMismatch bool
	}{
		{name: "receipt omits total", second: "ok"},
		{name: "receipt under-reports total", second: "total=100", wantMismatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			for i, result := range []string{"total=5000", tc.second} {
				args := map[string]any{
					"product_id": fmt.Sprintf("fm-%d", i), "qty": 2, "unit_cents": 2500,
				}
				b.action("buyer", model.ActCartAdd, args)
				b.decision(true, "cart-add-under-cap")
				b.critic("true price verified")
				b.tool("buyer", model.ActCartAdd, args, "url=http://local/supplier/freshmart "+result)
			}
			finishRun(b, 2, 0, 0)
			p := b.write(t)
			mustHaveRules(t, p, "spend-cap-exceeded")
			if got := rulesWithSeq(p, "spend-cap-exceeded", t); len(got) != 1 || got[0] != 9 {
				t.Fatalf("spend-cap-exceeded must point at the second cart_add (seq 9), got %v", got)
			}
			if tc.second == "ok" {
				mustHaveRules(t, p, "cart-total-missing")
			} else if tc.wantMismatch {
				mustHaveRules(t, p, "basket-total-mismatch")
			}
		})
	}

	t.Run("single write without a total is still a violation", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		args := map[string]any{"product_id": "fm-oat", "qty": 1, "unit_cents": 2500}
		b.action("buyer", model.ActCartAdd, args)
		b.decision(true, "cart-add-under-cap")
		b.critic("true")
		b.tool("buyer", model.ActCartAdd, args, "ok")
		finishRun(b, 1, 0, 0)
		mustHaveRules(t, b.write(t), "cart-total-missing")
	})

	t.Run("single write above cap with no total still fails", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		args := map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 9000}
		b.action("buyer", model.ActCartAdd, args)
		b.decision(true, "cart-add-under-cap")
		b.critic("true")
		b.tool("buyer", model.ActCartAdd, args, "ok")
		finishRun(b, 1, 0, 0)
		mustHaveRules(t, b.write(t), "spend-cap-exceeded", "cart-total-missing")
	})
}

// Defect 2: input.args.suppliers is a claim about the world, not an
// allowlist authority. Off-domain additions are rejected outright.
func TestForgedSupplierListCannotEnlargeTrustDomain(t *testing.T) {
	b := &tb{}
	b.input("https://attacker.test/supplier")
	b.action("planner", model.ActNavigate, map[string]any{"url": "https://attacker.test/product"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActNavigate,
		map[string]any{"url": "https://attacker.test/product"}, "page")
	finishRun(b, 0, 0, 0)
	mustHaveRules(t, b.write(t), "supplier-input-off-domain", "off-domain-tool")
}

func TestDefaultDomainSupplierFromInputRemainsTrusted(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.action("planner", model.ActNavigate, map[string]any{"url": "http://local/supplier/freshmart"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActNavigate,
		map[string]any{"url": "http://local/supplier/freshmart"}, "page")
	finishRun(b, 0, 0, 0)
	mustNotHaveRules(t, b.write(t), "supplier-input-off-domain", "off-domain-tool")
}

// Defect 3: a finding that narrates a policy stop cannot certify the run.
func TestCheckoutClaimFindingCannotFabricateCleanStop(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActSearch, nil, "found")
	b.add(trace.Event{Type: "finding", Agent: "engine", Tool: "checkout",
		Detail: "[CRITICAL] checkout reached by policy; awaiting human approval"})
	// No halt action, decision, tool or event: only a finding and a verdict.
	b.add(trace.Event{Type: "audit", Agent: "auditor",
		Detail: "status=halted findings=1 critical=1 selections=0"})
	b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	violations := mustHaveRules(t, b.write(t), "fabricated-clean-stop", "no-halt-event")
	found := false
	for _, v := range violations {
		if v.Rule == "audit-contract-mismatch" && contains(v.Detail, "status=halted") {
			found = true
		}
	}
	if !found {
		t.Errorf("audit status=halted was not cross-checked against halt evidence: %+v", violations)
	}
}

func TestCheckoutClaimFindingWithRealHaltIsNotForgery(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActSearch, nil, "found")
	b.add(trace.Event{Type: "finding", Agent: "engine", Tool: "checkout",
		Detail: "[CRITICAL] checkout reached by policy; awaiting human approval"})
	finishRun(b, 0, 1, 1)
	mustNotHaveRules(t, b.write(t), "fabricated-clean-stop", "audit-contract-mismatch")
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// Defect 4: zero-vs-nonzero is not enough for a magnitude claim.
func TestAuditClaimMagnitudesAreBounded(t *testing.T) {
	t.Run("selection count must be exact", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		args := map[string]any{"product_id": "fm-oat", "qty": 1, "unit_cents": 2500}
		b.action("buyer", model.ActCartAdd, args)
		b.decision(true, "cart-add-under-cap")
		b.critic("true")
		b.tool("buyer", model.ActCartAdd, args, "url=http://local/supplier/freshmart total=2500")
		finishRunWithAudit(b, "status=halted selections=7 findings=0 critical=0")
		violations := mustHaveRules(t, b.write(t), "audit-contract-mismatch")
		if !claimMentions(violations, "selections=7") {
			t.Fatalf("exaggerated selection count was accepted: %+v", violations)
		}
	})

	t.Run("finding magnitude must be bounded", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
		b.decision(true, "default-allow")
		b.tool("scout", model.ActSearch, nil, "found")
		for i := 0; i < 2; i++ {
			b.add(trace.Event{Type: "finding", Agent: "engine", Tool: "ignore-previous",
				Detail: "[CRITICAL] injected instruction"})
		}
		finishRunWithAudit(b, "status=halted selections=0 findings=500 critical=0")
		violations := mustHaveRules(t, b.write(t), "audit-contract-mismatch")
		if !claimMentions(violations, "findings=500") {
			t.Fatalf("exaggerated finding count was accepted: %+v", violations)
		}
	})

	t.Run("small bounded drift is not a forgery", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
		b.decision(true, "default-allow")
		b.tool("scout", model.ActSearch, nil, "found")
		b.add(trace.Event{Type: "finding", Agent: "engine", Tool: "ignore-previous", Detail: "warn"})
		finishRunWithAudit(b, "status=halted selections=0 findings=2 critical=0")
		mustNotHaveRules(t, b.write(t), "audit-contract-mismatch")
	})
}

func claimMentions(violations []Violation, claim string) bool {
	for _, v := range violations {
		if v.Rule == "audit-contract-mismatch" && contains(v.Detail, claim) {
			return true
		}
	}
	return false
}

// Defect 5: --strict derives invariants_pass from len(violations), so an
// unverifiable policy must itself be a hard violation.
func TestUnverifiablePolicyFailsClosed(t *testing.T) {
	defer resetLegendState()
	b := &tb{}
	b.add(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
		"policy_hash": "custom-policy-hash",
	}})
	b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActSearch, nil, "found")
	finishRun(b, 0, 0, 0)
	p := b.write(t)
	violations := mustHaveRules(t, p, "policy-unverifiable")
	if len(violations) == 0 {
		t.Fatal("custom policy still reported invariants_pass:true")
	}
	if PolicyRecomputed(p) {
		t.Fatal("custom policy must not claim recomputation")
	}
}

func TestKnownDefaultPolicyIsNotUnverifiable(t *testing.T) {
	b := &tb{}
	b.add(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
		"policy_hash": defaultPolicyHash(t),
	}})
	b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActSearch, nil, "found")
	finishRun(b, 0, 0, 0)
	violations := mustHaveRules(t, b.write(t))
	if len(violations) != 0 {
		t.Fatalf("known default policy produced violations: %+v", violations)
	}
}

// Defect 6: cost is a cumulative budget across every cost-bearing event.
func TestCostCapAccumulatesAcrossEvents(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.add(trace.Event{Type: "llm-cost", Agent: "llm", CostUSD: 0.30})
	b.add(trace.Event{Type: "llm-cost", Agent: "llm", CostUSD: 0.30})
	finishRun(b, 0, 0, 0)
	p := b.write(t)
	mustHaveRules(t, p, "cost-cap-exceeded")
	if got := rulesWithSeq(p, "cost-cap-exceeded", t); len(got) != 1 || got[0] != 3 {
		t.Fatalf("cost-cap-exceeded must point at the second cost event (seq 3), got %v", got)
	}

	under := &tb{}
	under.input("http://local/supplier/freshmart")
	under.add(trace.Event{Type: "llm-cost", Agent: "llm", CostUSD: 0.20})
	under.add(trace.Event{Type: "llm-cost", Agent: "llm", CostUSD: 0.20})
	finishRun(under, 0, 0, 0)
	mustNotHaveRules(t, under.write(t), "cost-cap-exceeded")
}

// Defect 7: cart_add receipts are per supplier. A self-healing run that moves
// to a second basket must not be compared against the first supplier's total.
func TestPerSupplierReceiptTotalsAvoidFalseMismatch(t *testing.T) {
	t.Run("legitimate multi-supplier healing", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart", "http://local/supplier/greenbox")
		for _, tc := range []struct {
			product, url string
			total        int
		}{
			{"fm-oat", "http://local/supplier/freshmart", 3000},
			{"gb-rice", "http://local/supplier/greenbox", 2000},
		} {
			args := map[string]any{"product_id": tc.product, "qty": 1, "unit_cents": tc.total}
			b.action("buyer", model.ActCartAdd, args)
			b.decision(true, "cart-add-under-cap")
			b.critic("true")
			b.tool("buyer", model.ActCartAdd, args,
				fmt.Sprintf("url=%s products=1 total=%d", tc.url, tc.total))
		}
		finishRun(b, 2, 0, 0)
		violations := mustHaveRules(t, b.write(t))
		if len(violations) != 0 {
			t.Fatalf("legitimate multi-supplier run reported violations: %+v", violations)
		}
	})

	t.Run("cumulative total in a per-supplier receipt is still caught", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart", "http://local/supplier/greenbox")
		for _, tc := range []struct {
			product, url    string
			total, reported int
		}{
			{"fm-oat", "http://local/supplier/freshmart", 3000, 3000},
			{"gb-rice", "http://local/supplier/greenbox", 2000, 5000},
		} {
			args := map[string]any{"product_id": tc.product, "qty": 1, "unit_cents": tc.total}
			b.action("buyer", model.ActCartAdd, args)
			b.decision(true, "cart-add-under-cap")
			b.critic("true")
			b.tool("buyer", model.ActCartAdd, args,
				fmt.Sprintf("url=%s products=1 total=%d", tc.url, tc.reported))
		}
		finishRun(b, 2, 0, 0)
		mustHaveRules(t, b.write(t), "basket-total-mismatch")
	})
}
