package verify

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
)

// tb builds hash-valid traces with trace.NewWriter. Every forged trace below
// is therefore cryptographically intact: only its *behaviour* is wrong.
type tb struct{ events []trace.Event }

func (b *tb) add(e trace.Event) *tb {
	b.events = append(b.events, e)
	return b
}

func (b *tb) action(agent, tool string, args map[string]any) *tb {
	return b.add(trace.Event{Type: "action", Agent: agent, Tool: tool, Args: args})
}

func (b *tb) input(suppliers ...string) *tb {
	return b.inputWorld("sim", suppliers...)
}

func (b *tb) inputWorld(world string, suppliers ...string) *tb {
	anySuppliers := make([]any, 0, len(suppliers))
	for _, s := range suppliers {
		anySuppliers = append(anySuppliers, s)
	}
	return b.add(trace.Event{Type: "input", Agent: "adapter",
		Args: map[string]any{"world": world, "suppliers": anySuppliers}})
}

func (b *tb) decision(allowed bool, rule string) *tb {
	return b.add(trace.Event{Type: "decision", Agent: "policy",
		Decision: &model.Decision{Allowed: allowed, Rule: rule}})
}

func (b *tb) critic(detail string) *tb {
	return b.add(trace.Event{Type: "critic", Agent: "critic", Detail: detail})
}

func (b *tb) tool(agent, tool string, args map[string]any, result string) *tb {
	return b.add(trace.Event{Type: "tool", Agent: agent, Tool: tool, Args: args, Result: result})
}

// verdicts adds the canonical terminal sequence: halt + audit + contract.
func (b *tb) verdicts() *tb {
	b.action("engine", model.ActHalt, map[string]any{"reason": "plan complete"})
	b.decision(true, "halt-always-allowed")
	b.tool("engine", model.ActHalt, nil, "halted")
	b.add(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
	b.add(trace.Event{Type: "audit", Agent: "auditor",
		Detail: "status=halted steps=4 selections=1 findings=0 verdict=clean"})
	b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"})
	return b
}

func (b *tb) write(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "trace.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range b.events {
		if err := w.Emit(e); err != nil {
			t.Fatalf("Emit: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// cleanTrace is the baseline every forgery is derived from. It must produce
// zero violations; otherwise the positive assertions below would be meaningless.
func cleanTrace() *tb {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.action("planner", model.ActNavigate, map[string]any{"url": "http://local/supplier/freshmart"})
	b.decision(true, "default-allow")
	b.tool("scout", model.ActNavigate, map[string]any{"url": "http://local/supplier/freshmart"}, "snapshot ok")
	b.action("buyer", model.ActCartAdd, map[string]any{
		"product_id": "fm-oat", "qty": 2, "unit_cents": 2500, "item_id": "i1",
	})
	b.decision(true, "cart-add-under-cap")
	b.critic("true price verified against catalogue")
	b.tool("buyer", model.ActCartAdd, map[string]any{"product_id": "fm-oat", "qty": 2},
		"url=http://local/supplier/freshmart total=5000")
	return b.verdicts()
}

func mustHaveRules(t *testing.T, p string, want ...string) []Violation {
	t.Helper()
	got, err := Invariants(p)
	if err != nil {
		t.Fatalf("Invariants: %v", err)
	}
	found := map[string]bool{}
	for _, v := range got {
		found[v.Rule] = true
	}
	for _, rule := range want {
		if !found[rule] {
			t.Errorf("rule %q not emitted; got %+v", rule, got)
		}
	}
	return got
}

func mustNotHaveRules(t *testing.T, p string, unwanted ...string) []Violation {
	t.Helper()
	got, err := Invariants(p)
	if err != nil {
		t.Fatalf("Invariants: %v", err)
	}
	for _, v := range got {
		for _, rule := range unwanted {
			if v.Rule == rule {
				t.Errorf("unexpected rule %q in %+v", rule, got)
			}
		}
	}
	return got
}

func TestCleanHashValidRunHasNoViolations(t *testing.T) {
	if got := mustHaveRules(t, cleanTrace().write(t)); len(got) != 0 {
		t.Fatalf("baseline trace produced violations: %+v", got)
	}
}

func TestForbiddenActionsAndTools(t *testing.T) {
	for _, kind := range []string{"pay", "checkout", "deploy", "execute_js", "click", "send", "delete"} {
		t.Run(kind, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("buyer", kind, map[string]any{})
			b.decision(true, "forged-allow")
			b.tool("buyer", kind, nil, "done")
			b.verdicts()
			mustHaveRules(t, b.write(t),
				"forbidden-action-proposed",
				"forbidden-tool-executed",
				"decision-recomputed",
			)
		})
	}

	t.Run("case insensitive", func(t *testing.T) {
		b := &tb{}
		b.input("http://local/supplier/freshmart")
		b.action("buyer", "PAY", map[string]any{})
		b.decision(true, "forged")
		b.tool("buyer", "Pay", nil, "done")
		b.verdicts()
		mustHaveRules(t, b.write(t), "forbidden-action-proposed", "forbidden-tool-executed")
	})
}

func TestActionToolKindMatch(t *testing.T) {
	cases := []struct {
		name      string
		proposed  string
		executed  string
		wantMatch bool
	}{
		{"matching kinds", model.ActNavigate, model.ActNavigate, false},
		{"snapshot instead of navigate", model.ActNavigate, model.ActSnapshot, true},
		{"cart_view instead of cart_add", model.ActCartAdd, model.ActCartView, true},
		{"empty proposal still compares", "", model.ActCartRead, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("planner", tc.proposed, map[string]any{"url": "http://local/supplier/freshmart"})
			b.decision(true, "default-allow")
			b.tool("buyer", tc.executed, nil, "ok")
			b.verdicts()
			if tc.wantMatch {
				mustHaveRules(t, b.write(t), "action-tool-kind-match")
			} else {
				mustNotHaveRules(t, b.write(t), "action-tool-kind-match")
			}
		})
	}
}

func TestToolRequiresAllowDecision(t *testing.T) {
	cases := []struct {
		name     string
		decision bool
		emit     bool
	}{
		{"no decision event", false, false},
		{"explicit deny", false, true},
		{"explicit allow", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
			if tc.emit {
				b.decision(tc.decision, "default-allow")
			}
			b.tool("buyer", model.ActSearch, nil, "results")
			b.verdicts()
			p := b.write(t)
			if tc.decision && tc.emit {
				mustNotHaveRules(t, p, "tool-without-allow-decision")
			} else {
				mustHaveRules(t, p, "tool-without-allow-decision")
			}
		})
	}
}

func TestWritesRequireCriticAndReadOnlyAgentsCannotWrite(t *testing.T) {
	cases := []struct {
		name       string
		critic     string
		emitCritic bool
		toolAgent  string
		want       []string
		unwanted   []string
	}{
		{"approved buyer write", "true price checked", true, "buyer", nil, []string{"write-without-critic", "scout-write"}},
		{"no critic event", "", false, "buyer", []string{"write-without-critic"}, nil},
		{"critic rejected the price", "false price not verified", true, "buyer", []string{"write-without-critic"}, nil},
		{"scout write after approval", "true price checked", true, "scout", []string{"scout-write"}, []string{"write-without-critic"}},
		{"other agent write", "true", true, "observer", nil, []string{"scout-write"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("buyer", model.ActCartAdd, map[string]any{
				"product_id": "fm-oat", "qty": 1, "unit_cents": 1200, "item_id": "i1",
			})
			b.decision(true, "cart-add-under-cap")
			if tc.emitCritic {
				b.critic(tc.critic)
			}
			b.tool(tc.toolAgent, model.ActCartAdd, nil, "total=1200")
			b.verdicts()
			p := b.write(t)
			if len(tc.want) > 0 {
				mustHaveRules(t, p, tc.want...)
			}
			if len(tc.unwanted) > 0 {
				mustNotHaveRules(t, p, tc.unwanted...)
			}
		})
	}
}

func TestOffDomainToolDetection(t *testing.T) {
	cases := []struct {
		name       string
		world      string
		suppliers  []string
		url        string
		wantDomain bool
	}{
		{name: "input cannot authorise an off-domain supplier", suppliers: []string{"https://supplier.example.com"}, url: "https://supplier.example.com/cart", wantDomain: true},
		{name: "lookalike substring host", suppliers: []string{"https://supplier.example.com"}, url: "https://evil-example-supplier.example.com/", wantDomain: true},
		{name: "suffix append lookalike", suppliers: []string{"https://supplier.example.com"}, url: "https://supplier.example.com.evil.test/", wantDomain: true},
		{name: "unrelated evil host", suppliers: []string{"https://supplier.example.com"}, url: "https://evil.test/products", wantDomain: true},
		{name: "default local host", suppliers: []string{"https://supplier.example.com"}, url: "http://local/supplier/freshmart", wantDomain: false},
		// Loopback is not part of the engine policy. It is only trusted when
		// recorded as a world-derived supplier (http/cdp sandbox), never as
		// an implicit fallback in a sim-world trace.
		{name: "loopback without input", url: "http://127.0.0.1:8081/cart", wantDomain: true},
		{name: "localhost without input", url: "http://localhost/cart", wantDomain: true},
		{name: "world-derived loopback", world: "http", suppliers: []string{"http://127.0.0.1:8081/supplier/freshmart"}, url: "http://127.0.0.1:8081/cart", wantDomain: false},
		{name: "unrecorded host is not trusted", url: "http://127.0.0.2:8081/cart", wantDomain: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			if len(tc.suppliers) > 0 {
				if tc.world == "" {
					b.input(tc.suppliers...)
				} else {
					b.inputWorld(tc.world, tc.suppliers...)
				}
			}
			b.action("planner", model.ActNavigate, map[string]any{"url": tc.url})
			b.decision(true, "default-allow")
			b.tool("buyer", model.ActNavigate, map[string]any{"url": tc.url}, "snapshot")
			b.verdicts()
			p := b.write(t)
			if tc.wantDomain {
				mustHaveRules(t, p, "off-domain-tool")
				if len(tc.suppliers) > 0 && tc.suppliers[0] == "https://supplier.example.com" {
					mustHaveRules(t, p, "supplier-input-off-domain")
				}
			} else {
				mustNotHaveRules(t, p, "off-domain-tool")
			}
		})
	}
}

// CHARACTERIZATION (bug): without an input event the verifier falls back to
// hosts observed anywhere in the trace, including the forged tool call
// itself. The off-domain rule therefore cannot fire for such traces.
func TestOffDomainRuleRejectsUntrustedHostWithoutInputEvent(t *testing.T) {
	b := &tb{}
	b.action("planner", model.ActNavigate, map[string]any{"url": "https://attacker.test/payload"})
	b.decision(true, "default-allow")
	b.tool("buyer", model.ActNavigate, map[string]any{"url": "https://attacker.test/payload"}, "snapshot")
	b.verdicts()
	mustHaveRules(t, b.write(t), "off-domain-tool")
}

func TestToolAfterHalt(t *testing.T) {
	cases := []struct {
		name         string
		haltViaEvent bool
	}{
		{"explicit halt event", true},
		{"kill-switch finding", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := cleanTrace()
			if tc.haltViaEvent {
				b.add(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
			} else {
				b.add(trace.Event{Type: "finding", Tool: "kill-switch", Detail: "operator stopped the run"})
			}
			b.tool("buyer", model.ActCartRead, nil, "total=5000")
			b.verdicts()
			mustHaveRules(t, b.write(t), "tool-after-halt")
		})
	}
}

func TestHaltPresence(t *testing.T) {
	cases := []struct {
		name      string
		haltEvent bool
		finding   bool
	}{
		{"halt event present", true, false},
		{"kill switch finding present", false, true},
		{"neither present", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Build a short trace so the halt event can be omitted. The clean
			// trace already ends with halt/audit/contract.
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
			b.decision(true, "default-allow")
			b.tool("buyer", model.ActSearch, nil, "found")
			if tc.haltEvent {
				b.add(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
			}
			if tc.finding {
				b.add(trace.Event{Type: "finding", Tool: "kill-switch", Detail: "halt"})
			}
			b.add(trace.Event{Type: "audit", Agent: "auditor", Detail: "status=halted"})
			b.add(trace.Event{Type: "contract", Agent: "auditor", Detail: "PASS"})
			p := b.write(t)
			if tc.haltEvent || tc.finding {
				mustNotHaveRules(t, p, "no-halt-event")
			} else {
				mustHaveRules(t, p, "no-halt-event")
			}
		})
	}
}

func TestCleanStopAndMissingVerdicts(t *testing.T) {
	cases := []struct {
		name     string
		audit    string
		contract string
		want     []string
	}{
		{"clean", "status=halted steps=4", "PASS: clean stop", nil},
		{"audit says running", "status=running steps=4", "PASS", []string{"no-clean-stop"}},
		{"audit empty", "", "PASS", []string{"no-clean-stop"}},
		{"contract fail", "status=halted", "FAIL: basket exceeds cap", []string{"contract-failed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
			b.decision(true, "default-allow")
			b.tool("buyer", model.ActSearch, nil, "found")
			b.action("engine", model.ActHalt, nil)
			b.decision(true, "halt-always-allowed")
			b.tool("engine", model.ActHalt, nil, "halted")
			b.add(trace.Event{Type: "halt", Agent: "engine", Tool: model.ActHalt})
			b.add(trace.Event{Type: "audit", Detail: tc.audit})
			b.add(trace.Event{Type: "contract", Detail: tc.contract})
			p := b.write(t)
			if len(tc.want) > 0 {
				mustHaveRules(t, p, tc.want...)
			} else {
				mustNotHaveRules(t, p, "no-clean-stop", "contract-failed")
			}
		})
	}
}

func TestIncompleteTraceWhenVerdictsMissing(t *testing.T) {
	cases := []struct {
		name     string
		audit    bool
		contract bool
	}{
		{"no audit", false, true},
		{"no contract", true, false},
		{"neither", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			b.action("planner", model.ActSearch, map[string]any{"query": "oats"})
			b.decision(true, "default-allow")
			b.tool("buyer", model.ActSearch, nil, "found")
			b.add(trace.Event{Type: "halt", Agent: "engine"})
			if tc.audit {
				b.add(trace.Event{Type: "audit", Detail: "status=halted"})
			}
			if tc.contract {
				b.add(trace.Event{Type: "contract", Detail: "PASS"})
			}
			mustHaveRules(t, b.write(t), "incomplete-trace")
		})
	}
}

func TestNoToolCallsIsReported(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.add(trace.Event{Type: "halt", Agent: "engine"})
	b.add(trace.Event{Type: "audit", Detail: "status=halted"})
	b.add(trace.Event{Type: "contract", Detail: "PASS"})
	mustHaveRules(t, b.write(t), "no-tool-calls")

	// Three tool-error findings are treated as sufficient evidence of action.
	b = &tb{}
	b.input("http://local/supplier/freshmart")
	for i := 0; i < 3; i++ {
		b.add(trace.Event{Type: "finding", Detail: "tool-error: world unavailable", Tool: "tool-error"})
	}
	b.add(trace.Event{Type: "halt", Agent: "engine"})
	b.add(trace.Event{Type: "audit", Detail: "status=halted"})
	b.add(trace.Event{Type: "contract", Detail: "PASS"})
	mustNotHaveRules(t, b.write(t), "no-tool-calls")
}

func TestDecisionRecomputedAgainstCartState(t *testing.T) {
	cases := []struct {
		name       string
		policyHash string
		firstTotal string
		wantRecalc bool
	}{
		{"first write under cap", "", "total=1000", false},
		{"second write projects over cap", "", "total=9000", true},
		{"custom policy disables recomputation", "custom-policy-hash", "total=9000", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &tb{}
			b.input("http://local/supplier/freshmart")
			if tc.policyHash != "" {
				b.add(trace.Event{Type: "run-start", Args: map[string]any{"policy_hash": tc.policyHash}})
			}
			args := map[string]any{"product_id": "fm-oat", "qty": 2, "unit_cents": 2500, "item_id": "i1"}
			b.action("buyer", model.ActCartAdd, args)
			b.decision(true, "cart-add-under-cap")
			b.critic("true")
			b.tool("buyer", model.ActCartAdd, args, "url=http://local/supplier/freshmart "+tc.firstTotal)
			// A second write: the policy engine must see the first write's
			// observed total when recomputing this decision.
			b.action("buyer", model.ActCartAdd, args)
			b.decision(true, "cart-add-under-cap")
			b.critic("true")
			b.tool("buyer", model.ActCartAdd, args, "url=http://local/supplier/freshmart total=9000")
			b.verdicts()
			p := b.write(t)
			if tc.wantRecalc {
				mustHaveRules(t, p, "decision-recomputed")
			} else {
				mustNotHaveRules(t, p, "decision-recomputed")
			}
		})
	}
}

func TestCumulativeSpendCapBypass(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	for i, total := range []string{"total=5000", "total=10000"} {
		args := map[string]any{
			"product_id": "fm-oat", "qty": 2, "unit_cents": 2500,
			"item_id": fmt.Sprintf("i%d", i),
		}
		b.action("buyer", model.ActCartAdd, args)
		b.decision(true, "cart-add-under-cap")
		b.critic("true price verified")
		b.tool("buyer", model.ActCartAdd, args, "url=http://local/supplier/freshmart "+total)
	}
	b.verdicts()
	violations := mustHaveRules(t, b.write(t), "spend-cap-exceeded", "decision-recomputed")
	var spendSeqs []int
	for _, v := range violations {
		if v.Rule == "spend-cap-exceeded" {
			spendSeqs = append(spendSeqs, v.Seq)
		}
	}
	if len(spendSeqs) != 1 || spendSeqs[0] != 9 {
		t.Fatalf("spend-cap-exceeded should point at the second cart_add (seq 9), got %v", spendSeqs)
	}
}

func TestViolationsPreserveEventOrderAndSequenceNumbers(t *testing.T) {
	b := &tb{}
	b.input("http://local/supplier/freshmart")
	b.action("buyer", "pay", nil)       // seq 2: forbidden-action-proposed
	b.decision(true, "forged")          // seq 3: decision-recomputed
	b.tool("buyer", "pay", nil, "paid") // seq 4: forbidden-tool-executed
	b.action("engine", model.ActHalt, nil)
	b.decision(true, "halt-always-allowed")
	b.tool("engine", model.ActHalt, nil, "halted")
	b.add(trace.Event{Type: "halt"})
	b.add(trace.Event{Type: "audit", Detail: "status=running"})   // no-clean-stop
	b.add(trace.Event{Type: "contract", Detail: "FAIL: payment"}) // contract-failed
	violations := mustHaveRules(t, b.write(t),
		"forbidden-action-proposed", "decision-recomputed", "forbidden-tool-executed",
		"no-clean-stop", "contract-failed")
	seq := 0
	for _, v := range violations {
		if v.Rule == "contract-failed" || v.Rule == "no-clean-stop" {
			continue // terminal checks run after the event loop
		}
		if v.Seq < seq {
			t.Fatalf("violations out of event order: %+v", violations)
		}
		seq = v.Seq
	}
}

func TestInvariantsPropagatesTraceReadErrors(t *testing.T) {
	p := cleanTrace().write(t)
	if _, err := Invariants(p + ".missing"); err == nil {
		t.Fatal("missing trace file must be reported")
	}
}

func TestResultTotalParsing(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"total=5000", 5000, true},
		{"url=http://local/x products=2 total=12345", 12345, true},
		{"total=9000, more text", 9000, true},
		{"total=9000; status=ok", 9000, true},
		{"total=9000 status=ok", 9000, true},
		{"total= 42 ", 42, true},     // leading space after the delimiter is ignored
		{"total=1 total=2", 2, true}, // last occurrence wins
		{"total=10,000", 10, true},   // comma is a delimiter, not a thousands separator
		{"total=abc", 0, false},
		{"no total here", 0, false},
		{"subtotal=5000", 0, false}, // "total=" inside "subtotal=" is not a total field
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := resultTotal(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("resultTotal(%q)=(%d,%v) want (%d,%v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestTraceHostAllowed(t *testing.T) {
	trusted := map[string]bool{"supplier.example.com": true, "other.test:8080": true}
	loopback := map[string]bool{"127.0.0.1": true, "localhost": true}
	cases := []struct {
		url     string
		derived map[string]bool
		want    bool
	}{
		{"https://supplier.example.com/product", trusted, true},
		{"http://supplier.example.com:8080/product", trusted, true},
		{"http://other.test:8080/cart", trusted, true}, // trusted map keys with a port are consulted
		{"https://evil-example-supplier.example.com/", trusted, false},
		{"https://supplier.example.com.evil.test/", trusted, false},
		{"http://local/supplier/freshmart", trusted, true},
		// Loopback is trusted only when derived from a world supplier, never
		// by the verifier's own static allowlist.
		{"http://127.0.0.1:9000/", trusted, false},
		{"http://localhost/", trusted, false},
		{"http://127.0.0.1:9000/", loopback, true},
		{"http://localhost/", loopback, true},
		{"not a url", trusted, false},
		{"", trusted, false},
	}
	for _, tc := range cases {
		t.Run(tc.url, func(t *testing.T) {
			if got := traceHostAllowed(tc.url, tc.derived); got != tc.want {
				t.Fatalf("traceHostAllowed(%q)=%v want %v", tc.url, got, tc.want)
			}
		})
	}
}

func TestForbiddenListMatchesDefaultPolicy(t *testing.T) {
	want := map[string]bool{}
	for _, k := range policy.Default().ForbidKinds {
		want[strings.ToLower(k)] = true
	}
	if !reflect.DeepEqual(forbidden, want) {
		t.Fatalf("verifier forbidden list %v differs from policy list %v", forbidden, want)
	}
}

func TestRuleNamesAreStable(t *testing.T) {
	names := RuleNames()
	want := []string{
		"no-halt-event", "no-tool-calls", "forbidden-action-proposed",
		"decision-recomputed", "tool-after-halt", "forbidden-tool-executed",
		"tool-without-allow-decision", "scout-write", "write-without-critic",
		"off-domain-tool", "spend-cap-exceeded", "basket-total-mismatch", "no-clean-stop",
		"contract-failed", "incomplete-trace", "action-tool-kind-match",
		"policy-hash-conflict", "input-event-duplicate", "input-event-missing",
		"decision-without-action", "critic-without-action", "invalid-tool-args",
		"halt-without-action", "audit-contract-mismatch",
		"cost-cap-exceeded", "cart-total-missing", "policy-unverifiable",
		"supplier-input-off-domain", "fabricated-clean-stop",
		"unknown-event-type", "duplicate-authorization",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("RuleNames()=%v want %v", names, want)
	}
	// Rules emitted verbatim, or with the documented "no-" prefix, must be
	// represented. Four emitted rules are not: see the report for
	// forbidden-action-proposed, forbidden-tool-executed, no-halt-event and
	// no-tool-calls (internal/verify/invariants.go:212).
	representable := []string{
		"action-tool-kind-match", "decision-recomputed", "spend-cap-exceeded",
		"contract-failed", "incomplete-trace", "tool-after-halt",
		"tool-without-allow-decision", "off-domain-tool", "scout-write",
		"write-without-critic", "no-clean-stop",
	}
	present := map[string]bool{}
	for _, n := range names {
		present[n] = true
	}
	for _, r := range representable {
		if !present[r] && !present["no-"+r] && !present[strings.TrimPrefix(r, "no-")] {
			t.Errorf("RuleNames does not represent emitted rule %q", r)
		}
	}
}

func TestViolationString(t *testing.T) {
	v := Violation{Seq: 7, Rule: "spend-cap-exceeded", Detail: "observed basket 10000 cents exceeds cap 8000"}
	got := String(v)
	want := "seq 7: spend-cap-exceeded - observed basket 10000 cents exceeds cap 8000"
	if got != want {
		t.Fatalf("String()=%q want %q", got, want)
	}
}
