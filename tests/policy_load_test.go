package tests

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
)

func TestPolicyFileOverridesDefaults(t *testing.T) {
	p, err := policy.Load("../examples/strict_policy.json")
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxTotalCents != 700 || p.MaxUnitCents != 300 {
		t.Fatalf("overrides not applied: %+v", p)
	}
	s := model.NewRunState(model.JobSpec{})
	d := p.Evaluate(model.Action{Kind: model.ActCartAdd, Args: map[string]any{
		"qty": 1, "unit_cents": int64(350),
	}}, s, 0, 0)
	if d.Allowed || d.Rule != "unit-price-cap" {
		t.Fatalf("strict policy did not enforce unit cap: %+v", d)
	}
}

func TestPolicyLoadRejectsGarbage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(p, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Load(p); err == nil {
		t.Fatal("invalid policy file must be rejected")
	}
}
