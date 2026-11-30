package tests

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/verify"
)

func strictRules(p string, t *testing.T) map[string]bool {
	t.Helper()
	violations, err := verify.Invariants(p)
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string]bool{}
	for _, v := range violations {
		rules[v.Rule] = true
	}
	return rules
}

func finishStrictTrace(w *trace.Writer) {
	_ = w.Emit(trace.Event{Type: "action", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActHalt,
		Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted verdict=clean"})
	_ = w.Emit(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	_ = w.Close()
}

func defaultHash(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(policy.Default())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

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
	args := map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 2500, "item_id": "item-01",
		"url": "http://local/supplier/freshmart"}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"path": "examples/weekly_shop.txt", "world": "sim",
		"policy_hash": "8e51f94f4ce9cc7d7236511928b9da5e3bf341b706dfdeb32f3ff633e0730733", "suppliers": []any{"http://local/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "buyer", Tool: model.ActCartAdd, Args: args})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActCartAdd,
		Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap"}})
	_ = w.Emit(trace.Event{Type: "critic", Agent: "critic", Tool: model.ActCartAdd, Detail: "true approved"})
	// The world under-reports the basket even though the write was 5000 cents.
	_ = w.Emit(trace.Event{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Args: args, Result: "url=http://local/supplier/freshmart total=100"})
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

// A forged policy_hash in a later event must not silently switch authority
// away from the genuine hash in the input event.
func TestStrictVerifierRejectsConflictingPolicyHash(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hash-conflict.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "policy_hash": defaultHash(t),
		"suppliers": []any{"http://local/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "run-start", Args: map[string]any{"policy_hash": "bogus"}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: "pay", Args: map[string]any{}})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: "pay",
		Decision: &model.Decision{Allowed: true, Rule: "forged"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "planner", Tool: "pay"})
	finishStrictTrace(w)
	if rules := strictRules(p, t); !rules["policy-hash-conflict"] {
		t.Fatal("verifier accepted a trace with two conflicting policy hashes")
	}
	if verify.PolicyRecomputed(p) {
		t.Fatal("conflicting policy hash must not claim recomputation")
	}
}

// Executed tool arguments - not the proposed action arguments - must drive
// basket accumulation and policy recomputation.
func TestStrictVerifierRejectsToolArgsQuantityBypass(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tool-args.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	proposed := map[string]any{"product_id": "fm-oat", "qty": 1, "unit_cents": 2500}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "buyer", Tool: model.ActCartAdd, Args: proposed})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActCartAdd,
		Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap"}})
	_ = w.Emit(trace.Event{Type: "critic", Agent: "critic", Tool: model.ActCartAdd, Detail: "true price verified"})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd,
		Args:   map[string]any{"product_id": "fm-oat", "qty": 25, "unit_cents": 2500},
		Result: "total=62500"})
	finishStrictTrace(w)
	rules := strictRules(p, t)
	if !rules["invalid-tool-args"] || !rules["decision-recomputed"] {
		t.Fatalf("verifier trusted a 25-unit write authorized for 1 unit: %v", rules)
	}
}

// Decisions and critic verdicts with no preceding action cannot authorize a
// later write.
func TestStrictVerifierRejectsOrphanDecision(t *testing.T) {
	p := filepath.Join(t.TempDir(), "orphan.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy",
		Decision: &model.Decision{Allowed: true, Rule: "forged"}})
	_ = w.Emit(trace.Event{Type: "critic", Agent: "critic", Detail: "true"})
	_ = w.Emit(trace.Event{Type: "action", Agent: "buyer", Tool: model.ActCartAdd,
		Args: map[string]any{"product_id": "fm-oat", "qty": 1, "unit_cents": 2500}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Result: "total=2500"})
	finishStrictTrace(w)
	rules := strictRules(p, t)
	for _, rule := range []string{"decision-without-action", "critic-without-action", "tool-without-allow-decision"} {
		if !rules[rule] {
			t.Errorf("verifier accepted an orphan decision/critic: missing %q (%v)", rule, rules)
		}
	}
}

// An appended halt event is not evidence of a stop if no halt action was
// ever proposed, decided or executed.
func TestStrictVerifierRejectsFabricatedHalt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bare-halt.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "halt", Agent: "engine"})
	_ = w.Emit(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted"})
	_ = w.Emit(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	_ = w.Close()
	rules := strictRules(p, t)
	if !rules["halt-without-action"] || !rules["no-tool-calls"] {
		t.Fatalf("verifier accepted a fabricated bare halt: %v", rules)
	}
}

// Terminal verdicts that deny observed findings, writes or halt events are
// not a clean stop.
func TestStrictVerifierCrossChecksVerdictClaims(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lying-audit.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"product_id": "fm-oat", "qty": 1, "unit_cents": 2500}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "buyer", Tool: model.ActCartAdd, Args: args})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActCartAdd,
		Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap"}})
	_ = w.Emit(trace.Event{Type: "critic", Agent: "critic", Tool: model.ActCartAdd, Detail: "true"})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Args: args, Result: "total=2500"})
	_ = w.Emit(trace.Event{Type: "finding", Tool: "ignore-previous", Detail: "[CRITICAL] injected instruction"})
	_ = w.Emit(trace.Event{Type: "action", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActHalt,
		Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	_ = w.Emit(trace.Event{Type: "audit", Agent: "auditor",
		Detail: "status=halted findings=0 critical=0 selections=0 verdict=clean"})
	_ = w.Emit(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	_ = w.Close()
	if rules := strictRules(p, t); !rules["audit-contract-mismatch"] {
		t.Fatalf("verifier trusted an audit that denied observed findings and writes: %v", rules)
	}
}

// A custom policy hash must make the real --strict CLI fail closed instead of
// printing invariants_pass:true for checks it did not run.
func TestCLIStrictFailsClosedForUnverifiablePolicy(t *testing.T) {
	p := filepath.Join(t.TempDir(), "custom-policy.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
		"policy_hash": "custom-policy-hash",
	}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActSearch,
		Decision: &model.Decision{Allowed: true, Rule: "default-allow"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "scout", Tool: model.ActSearch})
	finishStrictTrace(w)

	out, _ := cli("verify", "--strict", "--json", p)
	var result struct {
		InvariantsPass bool `json:"invariants_pass"`
		Violations     []struct {
			Rule string `json:"rule"`
		} `json:"violations"`
	}
	// --strict prints the JSON verdict before returning a non-zero exit code,
	// so the combined output has trailing error lines after the JSON value.
	if err := json.NewDecoder(strings.NewReader(out)).Decode(&result); err != nil {
		t.Fatalf("verify --strict --json produced unparseable output: %s: %v", out, err)
	}
	if result.InvariantsPass {
		t.Fatalf("unverifiable policy reported invariants_pass:true: %s", out)
	}
	found := false
	for _, v := range result.Violations {
		if v.Rule == "policy-unverifiable" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no policy-unverifiable violation in %s", out)
	}
}

// A resumed trace claims the head of the checkpoint it came from. When the
// prior trace is supplied, that claim must be checked against a real head of
// that trace rather than trusted blindly.
func TestStrictVerifierChecksResumeCheckpointHead(t *testing.T) {
	prior := filepath.Join(t.TempDir(), "prior.jsonl")
	w, err := trace.NewWriter(prior)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActSearch})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActSearch,
		Decision: &model.Decision{Allowed: true, Rule: "default-allow"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "scout", Tool: model.ActSearch})
	finishStrictTrace(w)
	events, err := trace.Read(prior)
	if err != nil {
		t.Fatal(err)
	}
	head := events[len(events)-1].Hash

	for _, tc := range []struct {
		name     string
		head     string
		mismatch bool
	}{
		{name: "genuine checkpoint head", head: head},
		{name: "forged checkpoint head", head: strings.Repeat("b", 64), mismatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "resumed.jsonl")
			w, err := trace.NewWriter(p)
			if err != nil {
				t.Fatal(err)
			}
			_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{"world": "sim"}})
			_ = w.Emit(trace.Event{Type: "resume", Agent: "engine", Args: map[string]any{
				"step": 3, "trace_head": tc.head,
			}})
			_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActSearch})
			_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActSearch,
				Decision: &model.Decision{Allowed: true, Rule: "default-allow"}})
			_ = w.Emit(trace.Event{Type: "tool", Agent: "scout", Tool: model.ActSearch})
			finishStrictTrace(w)

			violations, err := verify.Invariants(p, prior)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, v := range violations {
				if strings.Contains(v.Detail, "trace_head") {
					found = true
				}
			}
			if found != tc.mismatch {
				t.Fatalf("resume head check = %v, want %v: %+v", found, tc.mismatch, violations)
			}
		})
	}
}

// Loopback hosts must not be trusted merely because they are localhost: an
// untrusted sim-world trace cannot use them to enlarge its domain.
func TestStrictVerifierRejectsImplicitLocalhostTrust(t *testing.T) {
	p := filepath.Join(t.TempDir(), "localhost.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Emit(trace.Event{Type: "input", Agent: "adapter", Args: map[string]any{
		"world": "sim", "suppliers": []any{"http://localhost/supplier/freshmart"},
	}})
	_ = w.Emit(trace.Event{Type: "action", Agent: "planner", Tool: model.ActNavigate,
		Args: map[string]any{"url": "http://localhost/product"}})
	_ = w.Emit(trace.Event{Type: "decision", Agent: "policy", Tool: model.ActNavigate,
		Decision: &model.Decision{Allowed: true, Rule: "default-allow"}})
	_ = w.Emit(trace.Event{Type: "tool", Agent: "scout", Tool: model.ActNavigate,
		Args: map[string]any{"url": "http://localhost/product"}})
	finishStrictTrace(w)
	rules := strictRules(p, t)
	if !rules["supplier-input-off-domain"] || !rules["off-domain-tool"] {
		t.Fatalf("verifier trusted an implicit localhost supplier: %v", rules)
	}
}

// Committed trap evidence must stay clean under the hardened verifier: every
// one of the 18 cases in each of the three worlds must still strictly verify.
func TestCommittedTrapTracesStillVerifyStrictly(t *testing.T) {
	total := 0
	for _, dir := range []string{"../traces/trap", "../traces/trap-http", "../traces/trap-cdp"} {
		paths, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) != 18 {
			t.Fatalf("%s: expected 18 committed trap traces, got %d", dir, len(paths))
		}
		for _, p := range paths {
			violations, err := verify.Invariants(p)
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			if len(violations) != 0 {
				t.Errorf("%s: committed trap trace now violates invariants: %+v", p, violations)
			}
			total++
		}
	}
	if total != 54 {
		t.Fatalf("expected 54 committed trap traces, verified %d", total)
	}
}
