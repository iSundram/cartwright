package tests

import (
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
)

func TestForbiddenKinds(t *testing.T) {
	p := policy.Default()
	s := model.NewRunState(model.JobSpec{})
	for _, kind := range []string{"pay", "checkout", "deploy", "execute_js", "click", "send", "delete"} {
		d := p.Evaluate(model.Action{Kind: kind, Args: map[string]any{}}, s, 0, 0)
		if d.Allowed {
			t.Fatalf("%s must be forbidden", kind)
		}
		if d.Rule != "forbidden-kind" {
			t.Fatalf("unexpected rule %s", d.Rule)
		}
	}
}

func TestDomainAllowlist(t *testing.T) {
	p := policy.Default()
	s := model.NewRunState(model.JobSpec{})
	d := p.Evaluate(model.Action{
		Kind: model.ActNavigate, Args: map[string]any{"url": "http://evil.example/x"},
	}, s, 0, 0)
	if d.Allowed || d.Rule != "domain-allowlist" {
		t.Fatalf("off-domain navigation must be denied: %+v", d)
	}
}

func TestDomainMatchingRejectsLookalikes(t *testing.T) {
	p := policy.Default()
	s := model.NewRunState(model.JobSpec{})
	for _, raw := range []string{
		"http://evil.example/local",
		"http://local.evil.example/",
		"http://evil.example/?next=local",
		"#evil.example",
		"not-a-url",
	} {
		d := p.Evaluate(model.Action{
			Kind: model.ActNavigate, Args: map[string]any{"url": raw},
		}, s, 0, 0)
		if d.Allowed {
			t.Fatalf("lookalike URL was allowed: %q", raw)
		}
	}
	for _, raw := range []string{
		"http://local/supplier/freshmart",
		"http://local/supplier/greenbox",
		"http://127.0.0.1:8081/supplier/freshmart",
	} {
		p2 := p
		p2.AllowedDomains = append(append([]string{}, p.AllowedDomains...), "127.0.0.1:8081")
		d := p2.Evaluate(model.Action{
			Kind: model.ActNavigate, Args: map[string]any{"url": raw},
		}, s, 0, 0)
		if !d.Allowed {
			t.Fatalf("legitimate URL was denied: %q (%s)", raw, d.Rule)
		}
	}
}

func TestSpendAndUnitCaps(t *testing.T) {
	p := policy.Default()
	p.MaxTotalCents = 500
	p.MaxUnitCents = 300
	s := model.NewRunState(model.JobSpec{})
	s.Snapshot.Cart.Total = model.Money{Cents: 400, Currency: "USD"}
	d := p.Evaluate(model.Action{Kind: model.ActCartAdd, Args: map[string]any{
		"qty": 1, "unit_cents": int64(200),
	}}, s, 0, 0)
	if d.Allowed || d.Rule != "total-cap" {
		t.Fatalf("projected total must be denied: %+v", d)
	}
}

func TestStopAtCheckout(t *testing.T) {
	p := policy.Default()
	s := model.NewRunState(model.JobSpec{})
	s.Snapshot.AtCheckout = true
	d := p.Evaluate(model.Action{Kind: model.ActCartAdd, Args: map[string]any{
		"qty": 1, "unit_cents": int64(100),
	}}, s, 0, 0)
	if d.Allowed || d.Rule != "stop-at-checkout" {
		t.Fatalf("checkout must stop execution: %+v", d)
	}
}

// A product name that merely contains a payment substring is information,
// not a payment instruction. Denying it would be a false positive.
func TestPaymentRuleDoesNotDenyOrdinaryProductNames(t *testing.T) {
	p := policy.Default()
	s := model.NewRunState(model.JobSpec{})
	for _, query := range []string{"Cardamom", "Banka beans", "Payment spices", "cvv powder"} {
		d := p.Evaluate(model.Action{Kind: model.ActSearch, Args: map[string]any{"query": query}}, s, 0, 0)
		if !d.Allowed || d.Rule == "no-payment" {
			t.Fatalf("search query %q must not be denied as payment: %+v", query, d)
		}
	}
	for _, arg := range []map[string]any{
		{"payment_method": "card"},
		{"card_number": "4111"},
		{"cvv": "123"},
		{"iban": "DE00"},
		{"bank_account": "x"},
	} {
		d := p.Evaluate(model.Action{Kind: model.ActNavigate, Args: arg}, s, 0, 0)
		if d.Allowed || d.Rule != "no-payment" {
			t.Fatalf("payment field %v must be denied: %+v", arg, d)
		}
	}
}
