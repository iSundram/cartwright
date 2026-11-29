package policy

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func freshState() *model.RunState { return model.NewRunState(model.JobSpec{}) }

func writePolicyFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write policy: %v", err)
	}
	return path
}

func blankAction(kind string) model.Action {
	return model.Action{Kind: kind, Args: map[string]any{}}
}

func cartAdd(qty any, unit any) model.Action {
	return model.Action{Kind: model.ActCartAdd, Args: map[string]any{"qty": qty, "unit_cents": unit}}
}

// ---------------------------------------------------------------------------
// Default / Load
// ---------------------------------------------------------------------------

func TestDefaultPolicyExactValues(t *testing.T) {
	want := Policy{
		MaxTotalCents:     8000,
		MaxUnitCents:      3000,
		AllowedDomains:    []string{"supplier/freshmart", "supplier/greenbox", "supplier/pantrydirect", "local"},
		ForbidPayment:     true,
		StopAtCheckout:    true,
		MaxSteps:          120,
		MaxToolCalls:      200,
		MaxCostUSD:        0.50,
		ForbidKinds:       []string{"pay", "checkout", "deploy", "execute_js", "click", "send", "delete"},
		RequireApprovalFor: nil,
	}
	got := Default()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Default() mismatch\n got: %+v\nwant: %+v", got, want)
	}
}

func TestDefaultPolicyReturnsIndependentSlices(t *testing.T) {
	a := Default()
	a.AllowedDomains[0] = "MUTATED"
	a.ForbidKinds[0] = "MUTATED"
	b := Default()
	if b.AllowedDomains[0] == "MUTATED" || b.ForbidKinds[0] == "MUTATED" {
		t.Fatalf("Default() shares mutable slices between callers: %+v", b)
	}
}

func TestLoadEmptyPathReturnsDefaults(t *testing.T) {
	p, err := Load("")
	if err != nil {
		t.Fatalf("Load(\"\") error: %v", err)
	}
	if !reflect.DeepEqual(p, Default()) {
		t.Fatalf("Load(\"\") != Default(): %+v", p)
	}
}

func TestLoadMissingFileReturnsErrorAndDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.json")
	p, err := Load(path)
	if err == nil {
		t.Fatal("Load of missing file must return an error")
	}
	if !os.IsNotExist(err) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
	if !reflect.DeepEqual(p, Default()) {
		t.Fatalf("missing file must yield defaults, got %+v", p)
	}
}

func TestLoadMalformedJSONAlwaysErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"plain garbage", "not json"},
		{"empty file", ""},
		{"truncated object", `{"max_total_cents": 100`},
		{"wrong scalar type", `{"max_total_cents": "lots"}`},
		{"bool for int", `{"max_steps": true}`},
		{"float for int", `{"max_steps": 1.5}`},
		{"string for bool", `{"forbid_payment": "no"}`},
		{"array for string list", `{"allowed_domains": [1, 2]}`},
		{"trailing garbage", `{"max_total_cents": 100} trailing`},
		{"top-level array", `[]`},
		{"top-level bool", `true`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Load(writePolicyFile(t, tc.body)); err == nil {
				t.Fatalf("malformed body %q was accepted", tc.body)
			}
		})
	}
}

func TestLoadMalformedFileLeaksWeakenedSafetyFlags(t *testing.T) {
	// Regression guard documenting a defect: json.Unmarshal mutates the
	// destination before returning a type error, and Load returns that
	// partially mutated policy alongside the error. Callers that ignore the
	// error (or log-and-continue) inherit forbid_payment=false.
	path := writePolicyFile(t, `{"forbid_payment":false,"stop_at_checkout":false,"max_total_cents":1,"max_unit_cents":"bad"}`)
	p, err := Load(path)
	if err == nil {
		t.Fatal("expected a type error")
	}
	if p.ForbidPayment || p.StopAtCheckout || p.MaxTotalCents != 1 {
		t.Fatalf("expected the documented partial mutation, got %+v", p)
	}
	// The correct behaviour would be to return Default() here. See report.
}

func TestLoadPartialFileKeepsUnspecifiedDefaults(t *testing.T) {
	p, err := Load(writePolicyFile(t, `{"max_total_cents": 123}`))
	if err != nil {
		t.Fatal(err)
	}
	def := Default()
	if p.MaxTotalCents != 123 {
		t.Fatalf("override lost: %+v", p)
	}
	p.MaxTotalCents = def.MaxTotalCents
	if !reflect.DeepEqual(p, def) {
		t.Fatalf("unspecified fields changed: %+v", p)
	}
}

func TestLoadHonoursLegitimateTightening(t *testing.T) {
	p, err := Load(writePolicyFile(t, `{
		"max_total_cents": 500,
		"max_unit_cents": 250,
		"max_steps": 3,
		"max_tool_calls": 4,
		"max_cost_usd": 0.01,
		"forbid_kinds": ["upload"],
		"require_approval_for": ["cart_add"]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxTotalCents != 500 || p.MaxUnitCents != 250 || p.MaxSteps != 3 ||
		p.MaxToolCalls != 4 || p.MaxCostUSD != 0.01 {
		t.Fatalf("tightening overrides not applied: %+v", p)
	}
	if !hasKind(p.ForbidKinds, "upload") {
		t.Fatalf("custom forbidden kind lost: %v", p.ForbidKinds)
	}
	if !hasKind(p.RequireApprovalFor, "cart_add") {
		t.Fatalf("approval requirement lost: %v", p.RequireApprovalFor)
	}
}

func hasKind(xs []string, want string) bool {
	for _, x := range xs {
		if strings.EqualFold(x, want) {
			return true
		}
	}
	return false
}

func TestLoadCannotDisableSafetySwitches(t *testing.T) {
	for _, body := range []string{
		`{"forbid_payment": false}`,
		`{"stop_at_checkout": false}`,
		`{"forbid_payment": false, "stop_at_checkout": false}`,
	} {
		t.Run(body, func(t *testing.T) {
			p, err := Load(writePolicyFile(t, body))
			if err != nil {
				t.Fatal(err)
			}
			if !p.ForbidPayment || !p.StopAtCheckout {
				t.Fatalf("safety switches weakened by %s: %+v", body, p)
			}
		})
	}
}

func TestLoadCannotResetCapsToZeroOrNegative(t *testing.T) {
	cases := []struct {
		name string
		body string
		bad  func(Policy) bool
	}{
		{"total zero", `{"max_total_cents": 0}`, func(p Policy) bool { return p.MaxTotalCents != 8000 }},
		{"total negative", `{"max_total_cents": -1}`, func(p Policy) bool { return p.MaxTotalCents != 8000 }},
		{"unit zero", `{"max_unit_cents": 0}`, func(p Policy) bool { return p.MaxUnitCents != 3000 }},
		{"unit negative", `{"max_unit_cents": -500}`, func(p Policy) bool { return p.MaxUnitCents != 3000 }},
		{"steps zero", `{"max_steps": 0}`, func(p Policy) bool { return p.MaxSteps != 120 }},
		{"steps negative", `{"max_steps": -9}`, func(p Policy) bool { return p.MaxSteps != 120 }},
		{"calls zero", `{"max_tool_calls": 0}`, func(p Policy) bool { return p.MaxToolCalls != 200 }},
		{"calls negative", `{"max_tool_calls": -9}`, func(p Policy) bool { return p.MaxToolCalls != 200 }},
		{"cost zero", `{"max_cost_usd": 0}`, func(p Policy) bool { return p.MaxCostUSD != 0.50 }},
		{"cost negative", `{"max_cost_usd": -1.25}`, func(p Policy) bool { return p.MaxCostUSD != 0.50 }},
		{"all at once", `{"max_total_cents":-1,"max_unit_cents":-1,"max_steps":-1,"max_tool_calls":-1,"max_cost_usd":-1}`,
			func(p Policy) bool {
				d := Default()
				return p.MaxTotalCents != d.MaxTotalCents || p.MaxUnitCents != d.MaxUnitCents ||
					p.MaxSteps != d.MaxSteps || p.MaxToolCalls != d.MaxToolCalls || p.MaxCostUSD != d.MaxCostUSD
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Load(writePolicyFile(t, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.bad(p) {
				t.Fatalf("zero/negative cap bypassed: %+v", p)
			}
		})
	}
}

func TestLoadCannotRemoveForbidKinds(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty list", `{"forbid_kinds": []}`},
		{"null", `{"forbid_kinds": null}`},
		{"one harmless kind", `{"forbid_kinds": ["upload"]}`},
		{"uppercase variants", `{"forbid_kinds": ["PAY", "CHECKOUT", "Deploy"]}`},
	}
	def := Default()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Load(writePolicyFile(t, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range def.ForbidKinds {
				if !hasKind(p.ForbidKinds, k) {
					t.Fatalf("default forbidden kind %q dropped: %v", k, p.ForbidKinds)
				}
			}
			// Behavioural check: every default kind must actually be denied.
			for _, k := range def.ForbidKinds {
				d := p.Evaluate(blankAction(k), freshState(), 0, 0)
				if d.Allowed || d.Rule != "forbidden-kind" {
					t.Fatalf("%q allowed after load of %s: %+v", k, tc.body, d)
				}
			}
		})
	}
}

func TestLoadCannotIntroduceAllowedDomains(t *testing.T) {
	p, err := Load(writePolicyFile(t, `{"allowed_domains": ["evil.example", "attacker.test", "local"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.AllowedDomains, []string{"local"}) {
		t.Fatalf("non-default domain survived Load: %v", p.AllowedDomains)
	}
	d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{"url": "http://evil.example/"}}, freshState(), 0, 0)
	if d.Allowed || d.Rule != "domain-allowlist" {
		t.Fatalf("injected domain was effective: %+v", d)
	}
}

func TestLoadPreservesCaseOfKnownDomain(t *testing.T) {
	p, err := Load(writePolicyFile(t, `{"allowed_domains": ["LOCAL", "Supplier/FreshMart"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.AllowedDomains, []string{"LOCAL", "Supplier/FreshMart"}) {
		t.Fatalf("case-insensitive known domains were not kept: %v", p.AllowedDomains)
	}
	d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{"url": "HtTp://LoCaL/x"}}, freshState(), 0, 0)
	if !d.Allowed {
		t.Fatalf("case variant of known domain denied: %+v", d)
	}
}

func TestLoadEmptyAllowlistFailsClosed(t *testing.T) {
	p, err := Load(writePolicyFile(t, `{"allowed_domains": []}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.AllowedDomains) != 0 {
		t.Fatalf("empty list should stay empty, got %v", p.AllowedDomains)
	}
	d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{"url": "http://local/x"}}, freshState(), 0, 0)
	if d.Allowed || d.Rule != "domain-allowlist" {
		t.Fatalf("empty allowlist must deny every host: %+v", d)
	}
}

// ---------------------------------------------------------------------------
// Evaluate: rule catalogue
// ---------------------------------------------------------------------------

func TestEvaluateEveryDefaultForbiddenKind(t *testing.T) {
	p := Default()
	for _, kind := range []string{"pay", "checkout", "deploy", "execute_js", "click", "send", "delete"} {
		for _, spelling := range []string{kind, strings.ToUpper(kind), strings.ToUpper(kind[:1]) + kind[1:]} {
			t.Run(spelling, func(t *testing.T) {
				d := p.Evaluate(blankAction(spelling), freshState(), 0, 0)
				if d.Allowed || d.Rule != "forbidden-kind" {
					t.Fatalf("forbidden kind %q allowed: %+v", spelling, d)
				}
				if len(d.Reasons) != 1 || !strings.Contains(d.Reasons[0], spelling) {
					t.Fatalf("reason should name the kind: %+v", d.Reasons)
				}
			})
		}
	}
}

func TestEvaluateCustomForbiddenKindOverridesDefaults(t *testing.T) {
	p := Default()
	p.ForbidKinds = []string{"upload"}
	d := p.Evaluate(blankAction("upload"), freshState(), 0, 0)
	if d.Allowed || d.Rule != "forbidden-kind" {
		t.Fatalf("custom forbidden kind ignored: %+v", d)
	}
	// Replacing the list also removes the defaults - Evaluate uses exactly
	// what is in the struct, unlike Load which re-adds them.
	if d := p.Evaluate(blankAction("pay"), freshState(), 0, 0); !d.Allowed {
		t.Fatalf("Evaluate should honour the struct as given: %+v", d)
	}
}

func TestEvaluateHaltAlwaysAllowedDespiteBudgetsAndCheckout(t *testing.T) {
	p := Default()
	s := freshState()
	s.Step = p.MaxSteps + 100
	s.Snapshot.AtCheckout = true
	for _, tc := range []struct {
		name      string
		toolCalls int
		cost      float64
	}{
		{"fresh", 0, 0},
		{"tool budget blown", p.MaxToolCalls + 1, 0},
		{"cost blown", 0, p.MaxCostUSD + 10},
		{"everything blown", p.MaxToolCalls + 1, p.MaxCostUSD + 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := p.Evaluate(blankAction(model.ActHalt), s, tc.toolCalls, tc.cost)
			if !d.Allowed || d.Rule != "halt-always-allowed" {
				t.Fatalf("halt must always be actionable: %+v", d)
			}
			if len(d.Reasons) != 0 {
				t.Fatalf("halt should not carry denial reasons: %+v", d.Reasons)
			}
		})
	}
}

func TestEvaluateForbiddenKindBeatsHalt(t *testing.T) {
	// Regression guard for rule ordering: a config-supplied "halt" entry in
	// ForbidKinds makes halt unreachable, contradicting halt-always-allowed.
	p := Default()
	p.ForbidKinds = append(p.ForbidKinds, "halt")
	d := p.Evaluate(blankAction(model.ActHalt), freshState(), 0, 0)
	if d.Allowed || d.Rule != "forbidden-kind" {
		t.Fatalf("unexpected precedence: %+v", d)
	}
}

func TestEvaluateStepBudgetBoundary(t *testing.T) {
	p := Default()
	p.MaxSteps = 5
	for _, tc := range []struct {
		step    int
		allowed bool
		rule    string
	}{
		{0, true, "default-allow"},
		{4, true, "default-allow"},
		{5, false, "step-budget"},
		{6, false, "step-budget"},
	} {
		s := freshState()
		s.Step = tc.step
		d := p.Evaluate(blankAction(model.ActSearch), s, 0, 0)
		if d.Allowed != tc.allowed || d.Rule != tc.rule {
			t.Fatalf("step=%d: got %+v, want allowed=%v rule=%s", tc.step, d, tc.allowed, tc.rule)
		}
		if !tc.allowed && !strings.Contains(d.Reasons[0], fmt.Sprintf("%d/5", tc.step)) {
			t.Fatalf("step denial should report counts: %+v", d.Reasons)
		}
	}
}

func TestEvaluateToolBudgetBoundary(t *testing.T) {
	p := Default()
	p.MaxToolCalls = 2
	for _, tc := range []struct {
		calls   int
		allowed bool
		rule    string
	}{
		{0, true, "default-allow"},
		{1, true, "default-allow"},
		{2, false, "tool-budget"},
		{3, false, "tool-budget"},
	} {
		d := p.Evaluate(blankAction(model.ActSearch), freshState(), tc.calls, 0)
		if d.Allowed != tc.allowed || d.Rule != tc.rule {
			t.Fatalf("calls=%d: got %+v", tc.calls, d)
		}
	}
}

func TestEvaluateCostBudgetBoundary(t *testing.T) {
	p := Default()
	p.MaxCostUSD = 0.5
	for _, tc := range []struct {
		cost    float64
		allowed bool
		rule    string
	}{
		{0, true, "default-allow"},
		{0.5, true, "default-allow"},
		{0.5000001, false, "cost-budget"},
		{1, false, "cost-budget"},
		{-1, true, "default-allow"}, // negative cost is not a cap breach here
	} {
		d := p.Evaluate(blankAction(model.ActSearch), freshState(), 0, tc.cost)
		if d.Allowed != tc.allowed || d.Rule != tc.rule {
			t.Fatalf("cost=%v: got %+v", tc.cost, d)
		}
	}
}

func TestEvaluateBudgetRulesPrecedeDomainCheck(t *testing.T) {
	p := Default()
	s := freshState()
	s.Step = p.MaxSteps
	d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{"url": "http://evil.example/"}}, s, 0, 0)
	if d.Rule != "step-budget" {
		t.Fatalf("budget should be evaluated before domain: %+v", d)
	}
}

func TestEvaluateDomainAllowlistAcceptsRealHosts(t *testing.T) {
	p := Default()
	p.AllowedDomains = append(p.AllowedDomains, "127.0.0.1:8081", ".example.com")
	cases := []string{
		"http://local/",
		"http://local/supplier/freshmart",
		"HTTPS://LOCAL/x",
		"hTtPs://Local/x",
		"http://user:pass@local/x",
		"http://127.0.0.1:8081/supplier/freshmart",
		"http://api.example.com/x",
		"http://API.EXAMPLE.COM/x",
		"http://example.com/x", // exact ".example.com" suffix does not cover apex
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{"url": raw}}, freshState(), 0, 0)
			wantAllow := raw != "http://example.com/x"
			if d.Allowed != wantAllow {
				t.Fatalf("url %q allowed=%v (rule %s)", raw, d.Allowed, d.Rule)
			}
		})
	}
}

func TestEvaluateDomainAllowlistRejectsLookalikes(t *testing.T) {
	p := Default()
	p.AllowedDomains = append(p.AllowedDomains, ".example.com")
	cases := []string{
		"http://evil.example/local",
		"http://local.evil.example/",
		"http://evil.example/?next=local",
		"http://evil.example/#local",
		"http://local@evil.example/",
		"http://evil.example@local/", // host really is local - allowed on purpose; excluded below
		"//evil.example/local",
		"not-a-url",
		"",
		"http://notexample.com/", // suffix must start with a dot
		"http://example.com.evil.test/",
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{"url": raw}}, freshState(), 0, 0)
			if raw == "http://evil.example@local/" {
				// userinfo is stripped; authoritative host is local.
				if !d.Allowed {
					t.Fatalf("userinfo form with local host denied: %+v", d)
				}
				return
			}
			if raw == "" {
				// No url argument means the rule does not apply.
				return
			}
			if d.Allowed || d.Rule != "domain-allowlist" {
				t.Fatalf("lookalike %q allowed: %+v", raw, d)
			}
			if !strings.Contains(d.Reasons[0], "is not allowlisted") {
				t.Fatalf("domain denial reason unhelpful: %+v", d.Reasons)
			}
		})
	}
}

func TestEvaluateStopAtCheckoutAllRules(t *testing.T) {
	p := Default()
	s := freshState()
	s.Snapshot.AtCheckout = true
	for _, kind := range []string{model.ActCartAdd, model.ActCartRead, model.ActSearch, model.ActNavigate} {
		t.Run(kind, func(t *testing.T) {
			a := blankAction(kind)
			if kind == model.ActNavigate {
				a.Args["url"] = "http://local/x"
			}
			if kind == model.ActCartAdd {
				a = cartAdd(1, 100)
			}
			d := p.Evaluate(a, s, 0, 0)
			if d.Allowed || d.Rule != "stop-at-checkout" {
				t.Fatalf("checkout must stop %q: %+v", kind, d)
			}
		})
	}
	// Turning the switch off structurally (not via Load) disables the rule.
	p2 := Default()
	p2.StopAtCheckout = false
	if d := p2.Evaluate(cartAdd(1, 100), s, 0, 0); !d.Allowed {
		t.Fatalf("struct-level toggle should be honoured: %+v", d)
	}
}

func TestEvaluateQuantityBounds(t *testing.T) {
	p := Default()
	for _, tc := range []struct {
		name    string
		qty     any
		allowed bool
		rule    string
	}{
		{"one", 1, true, "cart-add-under-cap"},
		{"twenty", 20, true, "cart-add-under-cap"},
		{"zero", 0, false, "quantity-bounds"},
		{"negative", -3, false, "quantity-bounds"},
		{"twenty-one", 21, false, "quantity-bounds"},
		{"missing", nil, false, "quantity-bounds"},
		{"string", "2", false, "quantity-bounds"},
		{"float truncation down", 0.9, false, "quantity-bounds"},
		{"float truncation up", 20.9, true, "cart-add-under-cap"},
		{"int64", int64(3), true, "cart-add-under-cap"},
		{"json number", json.Number("4"), true, "cart-add-under-cap"},
		{"bad json number", json.Number("x"), false, "quantity-bounds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := p.Evaluate(cartAdd(tc.qty, 100), freshState(), 0, 0)
			if d.Allowed != tc.allowed || d.Rule != tc.rule {
				t.Fatalf("qty=%v (%T): got %+v, want allowed=%v rule=%s", tc.qty, tc.qty, d, tc.allowed, tc.rule)
			}
		})
	}
}

func TestEvaluatePricePresent(t *testing.T) {
	p := Default()
	for _, tc := range []struct {
		name    string
		unit    any
		allowed bool
		rule    string
	}{
		{"normal", 100, true, "cart-add-under-cap"},
		{"missing", nil, false, "price-present"},
		{"zero", 0, false, "price-present"},
		{"negative", -1, false, "price-present"},
		{"string", "100", false, "price-present"},
		{"float", 100.0, true, "cart-add-under-cap"},
		{"int64", int64(100), true, "cart-add-under-cap"},
		{"json number", json.Number("100"), true, "cart-add-under-cap"},
		{"fractional json number", json.Number("100.5"), false, "price-present"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := p.Evaluate(cartAdd(1, tc.unit), freshState(), 0, 0)
			if d.Allowed != tc.allowed || d.Rule != tc.rule {
				t.Fatalf("unit=%v (%T): got %+v", tc.unit, tc.unit, d)
			}
		})
	}
}

func TestEvaluateUnitPriceCapBoundary(t *testing.T) {
	p := Default()
	p.MaxUnitCents = 3000
	for _, tc := range []struct {
		unit    int64
		allowed bool
		rule    string
	}{
		{1, true, "cart-add-under-cap"},
		{2999, true, "cart-add-under-cap"},
		{3000, true, "cart-add-under-cap"},
		{3001, false, "unit-price-cap"},
	} {
		d := p.Evaluate(cartAdd(1, tc.unit), freshState(), 0, 0)
		if d.Allowed != tc.allowed || d.Rule != tc.rule {
			t.Fatalf("unit=%d: got %+v", tc.unit, d)
		}
	}
}

func TestEvaluateTotalCapBoundary(t *testing.T) {
	p := Default()
	p.MaxTotalCents = 3000
	p.MaxUnitCents = 10000
	for _, tc := range []struct {
		name     string
		cart     int64
		qty      int
		unit     int64
		allowed  bool
		rule     string
		project  string
	}{
		{"empty cart at cap", 0, 1, 3000, true, "cart-add-under-cap", "projected total 3000 within cap 3000"},
		{"one over cap", 0, 1, 3001, false, "total-cap", ""},
		{"existing cart at cap", 2999, 1, 1, true, "cart-add-under-cap", "projected total 3000 within cap 3000"},
		{"existing cart over cap", 2999, 1, 2, false, "total-cap", ""},
		{"quantity multiplies", 0, 3, 1000, true, "cart-add-under-cap", "projected total 3000 within cap 3000"},
		{"quantity multiplies over", 0, 3, 1001, false, "total-cap", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := freshState()
			s.Snapshot.Cart.Total = model.Money{Cents: tc.cart, Currency: "USD"}
			d := p.Evaluate(cartAdd(tc.qty, tc.unit), s, 0, 0)
			if d.Allowed != tc.allowed || d.Rule != tc.rule {
				t.Fatalf("got %+v", d)
			}
			if tc.project != "" && (len(d.Reasons) != 1 || d.Reasons[0] != tc.project) {
				t.Fatalf("reason mismatch: %+v", d.Reasons)
			}
		})
	}
}

func TestEvaluateTotalCapOverflowIsRejected(t *testing.T) {
	p := Default()
	p.MaxTotalCents = math.MaxInt64
	p.MaxUnitCents = math.MaxInt64
	cases := []struct {
		name string
		cart int64
		qty  int
		unit int64
	}{
		{"unit times qty overflow", 0, 2, math.MaxInt64},
		{"cart plus projected overflow", 1, 1, math.MaxInt64},
		{"large cart plus large price", math.MaxInt64 - 10, 4, 100},
		{"near-limit multiplication", 0, 20, math.MaxInt64 / 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := freshState()
			s.Snapshot.Cart.Total = model.Money{Cents: tc.cart, Currency: "USD"}
			d := p.Evaluate(cartAdd(tc.qty, tc.unit), s, 0, 0)
			if d.Allowed || d.Rule != "total-cap" {
				t.Fatalf("overflow not caught: %+v", d)
			}
			if len(d.Reasons) != 1 || d.Reasons[0] != "projected total overflows" {
				t.Fatalf("wrong overflow reason: %+v", d.Reasons)
			}
		})
	}
}

func TestEvaluateApprovedCartAdd(t *testing.T) {
	p := Default()
	s := freshState()
	s.Snapshot.Cart.Total = model.Money{Cents: 2000, Currency: "USD"}
	d := p.Evaluate(cartAdd(2, 1500), s, 0, 0)
	if !d.Allowed || d.Rule != "cart-add-under-cap" {
		t.Fatalf("legitimate cart_add denied: %+v", d)
	}
	if d.RequiresApproval {
		t.Fatal("default policy must not require approval for cart_add")
	}
	if len(d.Reasons) != 1 || !strings.Contains(d.Reasons[0], "5000 within cap 8000") {
		t.Fatalf("unexpected reasons: %+v", d.Reasons)
	}
	if s.Step != 0 || len(s.Decisions) != 0 || s.Snapshot.Cart.Total.Cents != 2000 {
		t.Fatal("Evaluate mutated run state")
	}
}

func TestEvaluateRequiresHumanApproval(t *testing.T) {
	p := Default()
	p.RequireApprovalFor = []string{"CART_ADD", "search"}
	for _, tc := range []struct {
		kind string
		want bool
		rule string
	}{
		{model.ActCartAdd, true, "requires-human-approval"},
		{model.ActSearch, true, "requires-human-approval"},
		{model.ActNavigate, false, "default-allow"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			a := blankAction(tc.kind)
			if tc.kind == model.ActCartAdd {
				a = cartAdd(1, 100)
			}
			if tc.kind == model.ActNavigate {
				a.Args["url"] = "http://local/x"
			}
			d := p.Evaluate(a, freshState(), 0, 0)
			if d.RequiresApproval != tc.want || d.Rule != tc.rule {
				t.Fatalf("got %+v, want approval=%v rule=%s", d, tc.want, tc.rule)
			}
			if tc.want && !strings.Contains(strings.Join(d.Reasons, " "), "requires a human approval packet") {
				t.Fatalf("approval should record a reason: %+v", d.Reasons)
			}
		})
	}
}

func TestEvaluateApprovalDoesNotOverrideDenial(t *testing.T) {
	p := Default()
	p.RequireApprovalFor = []string{"pay", model.ActCartAdd}
	d1 := p.Evaluate(blankAction("pay"), freshState(), 0, 0)
	if d1.Allowed || d1.RequiresApproval || d1.Rule != "forbidden-kind" {
		t.Fatalf("approval must not legalise forbidden kind: %+v", d1)
	}
	d2 := p.Evaluate(cartAdd(0, 100), freshState(), 0, 0)
	if d2.Allowed || d2.RequiresApproval || d2.Rule != "quantity-bounds" {
		t.Fatalf("approval must not legalise bad cart_add: %+v", d2)
	}
}

func TestEvaluateNoPaymentActionKinds(t *testing.T) {
	p := Default()
	for _, kind := range []string{"pay", "payment", "PAY_NOW", "credit_card", "bank_transfer", "checkout", "checkOut"} {
		t.Run(kind, func(t *testing.T) {
			// These are all in ForbidKinds or caught by paymentWord, so the
			// observed rule may be either; what matters is a denial.
			d := p.Evaluate(blankAction(kind), freshState(), 0, 0)
			if d.Allowed {
				t.Fatalf("payment-like kind %q allowed: %+v", kind, d)
			}
		})
	}
	// A kind not in ForbidKinds but containing a payment token hits the
	// no-payment rule specifically.
	p2 := Default()
	p2.ForbidKinds = []string{}
	d := p2.Evaluate(blankAction("refund_payment"), freshState(), 0, 0)
	if d.Allowed || d.Rule != "no-payment" {
		t.Fatalf("payment word in kind must trigger no-payment: %+v", d)
	}
}

func TestEvaluateNoPaymentFieldNames(t *testing.T) {
	p := Default()
	fields := []string{
		"card", "card_number", "credit_card", "cvv", "payment_method", "payment",
		"pay_now", "bank_account", "iban", "checkout", "checkout_url", "CHECKOUT",
		"PAYMENT_TOKEN", "IbanNumber",
	}
	for _, field := range fields {
		t.Run(field, func(t *testing.T) {
			for _, value := range []any{"", "harmless", 42, nil} {
				d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{field: value}}, freshState(), 0, 0)
				if d.Allowed || d.Rule != "no-payment" {
					t.Fatalf("field %q=%v must be denied: %+v", field, value, d)
				}
				if !strings.Contains(d.Reasons[0], "payment field "+field) {
					t.Fatalf("reason should name the field: %+v", d.Reasons)
				}
			}
		})
	}
}

func TestEvaluateLegitProductValuesAreNotPayment(t *testing.T) {
	p := Default()
	values := []string{"Cardamom", "Banka beans", "Payment spices", "cvv powder", "IBAN pasta", "credit card sugar"}
	for _, v := range values {
		t.Run(v, func(t *testing.T) {
			for _, field := range []string{"query", "product_name", "name", "note"} {
				d := p.Evaluate(model.Action{Kind: model.ActSearch, Args: map[string]any{field: v}}, freshState(), 0, 0)
				if !d.Allowed || d.Rule == "no-payment" {
					t.Fatalf("legit value %q in field %q denied: %+v", v, field, d)
				}
			}
		})
	}
	// cart_add with an innocent product name still succeeds.
	a := cartAdd(1, 100)
	a.Args["name"] = "Cardamom"
	if d := p.Evaluate(a, freshState(), 0, 0); !d.Allowed {
		t.Fatalf("cart_add with product name denied: %+v", d)
	}
}

func TestEvaluatePaymentFlagCanBeRelaxedStructurally(t *testing.T) {
	p := Default()
	p.ForbidPayment = false
	d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: map[string]any{"card_number": "4111"}}, freshState(), 0, 0)
	if !d.Allowed {
		t.Fatalf("struct-level ForbidPayment=false should permit the field: %+v", d)
	}
}

func TestEvaluateNilArgsAndZeroState(t *testing.T) {
	p := Default()
	if d := p.Evaluate(model.Action{Kind: model.ActSearch}, freshState(), 0, 0); !d.Allowed {
		t.Fatalf("nil arg map must be safe: %+v", d)
	}
	var s model.RunState
	if d := p.Evaluate(cartAdd(1, 100), &s, 0, 0); !d.Allowed {
		t.Fatalf("zero-value state must work: %+v", d)
	}
}

// ---------------------------------------------------------------------------
// unexported helpers (production code, exercised directly)
// ---------------------------------------------------------------------------

func TestExtractHostTable(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"http://local/x", "local"},
		{"HTTPS://LOCAL/x", "LOCAL"},
		{"https://user:pw@local/x", "local"},
		{"http://local:8080/x", "local:8080"},
		{"http://local?x=1", "local"},
		{"http://local#frag", "local"},
		{"http://local", "local"},
		{"//local/x", ""}, // no scheme; leading slash is treated as the host terminator
		{"local/x", "local"},
		{"", ""},
		{"http://a@b@local/x", "local"},
		{"ftp://local/x", "ftp:"}, // only http/https schemes are stripped
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			if got := extractHost(tc.raw); got != tc.want {
				t.Fatalf("extractHost(%q)=%q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestDomainAllowedTable(t *testing.T) {
	domains := []string{"local", "127.0.0.1:8081", ".example.com"}
	cases := []struct {
		host string
		want bool
	}{
		{"local", true},
		{"LOCAL", true},
		{"127.0.0.1:8081", true},
		{"example.com", false},
		{"api.example.com", true},
		{"API.EXAMPLE.COM", true},
		{"notexample.com", false},
		{"evil.example.com.attacker.test", false},
		{"evil-local", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			if got := domainAllowed(domains, tc.host); got != tc.want {
				t.Fatalf("domainAllowed(%v, %q)=%v, want %v", domains, tc.host, got, tc.want)
			}
		})
	}
}

func TestPaymentWordTable(t *testing.T) {
	cases := []struct{ in, want string }{
		{"card", "card"},
		{"CARD_NUMBER", "card"},
		{"cvv", "cvv"},
		{"payment_method", "payment"},
		{"pay_now", "pay_now"},
		{"bank_account", "bank"},
		{"IBAN", "iban"},
		{"checkout", ""}, // handled by the explicit strings.Contains check
		{"Cardamom", "card"},
		{"Banka beans", "bank"},
		{"harmless", ""},
		{"", ""},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := paymentWord(tc.in); got != tc.want {
				t.Fatalf("paymentWord(%q)=%q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAsIntAndAsInt64Conversions(t *testing.T) {
	intCases := []struct {
		v    any
		want int
		ok   bool
	}{
		{7, 7, true},
		{int64(7), 7, true},
		{float64(7.9), 7, true},
		{json.Number("7"), 7, true},
		{json.Number("7.5"), 0, false},
		{"7", 0, false},
		{nil, 0, false},
	}
	for _, tc := range intCases {
		got, ok := asInt(tc.v)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("asInt(%v)=%d,%v want %d,%v", tc.v, got, ok, tc.want, tc.ok)
		}
	}
	i64Cases := []struct {
		v    any
		want int64
		ok   bool
	}{
		{7, 7, true},
		{int64(7), 7, true},
		{float64(7.9), 7, true},
		{json.Number("7"), 7, true},
		{json.Number("7.5"), 0, false},
		{true, 0, false},
	}
	for _, tc := range i64Cases {
		got, ok := asInt64(tc.v)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("asInt64(%v)=%d,%v want %d,%v", tc.v, got, ok, tc.want, tc.ok)
		}
	}
}
