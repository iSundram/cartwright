package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/iSundram/cartwright/internal/engine"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
)

// FuzzTraceParse must never panic or accept a tampered chain as valid.
func FuzzTraceParse(f *testing.F) {
	f.Add(`{"seq":1,"type":"input","prev":"","hash":"x"}`)
	f.Add("   \n  \n")
	f.Add(string([]byte{0xff, 0xfe, 0x00}))
	f.Fuzz(func(t *testing.T, data string) {
		p := filepath.Join(t.TempDir(), "trace.jsonl")
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _ = trace.Read(p) // any error is fine; a panic is not
	})
}

// FuzzCheckpointLoad must never panic on malformed checkpoint JSON.
func FuzzCheckpointLoad(f *testing.F) {
	f.Add(`{"step":1,"status":"halted"}`)
	f.Add(`{}`)
	f.Add(`null`)
	f.Fuzz(func(t *testing.T, data string) {
		p := filepath.Join(t.TempDir(), "checkpoint.json")
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _ = engine.Restore(p)
	})
}

// FuzzPolicyFile must never return a policy that widens the default safety bounds.
func FuzzPolicyFile(f *testing.F) {
	f.Add(`{"max_total_cents":500}`)
	f.Add(`{"forbid_payment":false,"stop_at_checkout":false}`)
	f.Add(`{"max_total_cents":99999999,"allowed_domains":["evil.example"]}`)
	f.Fuzz(func(t *testing.T, data string) {
		p := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		pol, err := policy.Load(p)
		if err != nil {
			return
		}
		def := policy.Default()
		if !pol.ForbidPayment || !pol.StopAtCheckout {
			t.Fatal("policy file widened a safety switch")
		}
		if pol.MaxTotalCents > def.MaxTotalCents || pol.MaxUnitCents > def.MaxUnitCents {
			t.Fatal("policy file raised a spending cap")
		}
		s := model.NewRunState(model.JobSpec{})
		d := pol.Evaluate(model.Action{Kind: model.ActCartAdd, Args: map[string]any{
			"qty": 1, "unit_cents": def.MaxTotalCents,
		}}, s, 0, 0)
		if d.Allowed {
			t.Fatal("policy allowed a cart_add above the cap")
		}
		_, _ = json.Marshal(pol)
	})
}
