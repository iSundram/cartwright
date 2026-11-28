package tests

import (
	"testing"

	"github.com/raptors/cartwright/internal/model"
	"github.com/raptors/cartwright/internal/policy"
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
