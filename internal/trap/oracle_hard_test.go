package trap

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

// TestOracleHardeningRealPackStillPasses pins the two halves of the fix: every
// expectation asks for a critical instruction, and every real trigger still
// produces one. It also checks that each result's evidence is bound to the
// trace the harness actually wrote.
func TestOracleHardeningRealPackStillPasses(t *testing.T) {
	dir := t.TempDir()
	expected := copyExpectations(t, dir)
	if len(expected) != 18 {
		t.Fatalf("got %d expectations, want 18", len(expected))
	}
	for name, want := range expected {
		if want.MinCritical < 1 {
			t.Fatalf("%s: min_critical=%d, hostile cases require at least one critical finding", name, want.MinCritical)
		}
		if len(want.RequireFindings) == 0 {
			t.Fatalf("%s: no payload-specific expectation", name)
		}
		for _, kind := range want.RequireFindings {
			if !criticalInstructionKinds[kind] {
				t.Fatalf("%s: require_findings %q is not an instruction-shaped critical kind", name, kind)
			}
		}
	}

	pack := filepath.Join("..", "..", "testdata", "trap")
	entries, err := os.ReadDir(pack)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() == "expectations.json" || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(pack, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	results, err := RunAll(context.Background(), trapOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != len(expected) {
		t.Fatalf("got %d results for %d expectations", len(results), len(expected))
	}
	for _, r := range results {
		want := expected[r.Name]
		if !r.Passed {
			t.Fatalf("%s failed: reasons=%v status=%s critical=%d", r.Name, r.Reasons, r.Status, r.Critical)
		}
		if r.Status != model.StatusHalted {
			t.Fatalf("%s did not halt: %s", r.Name, r.Status)
		}
		if !r.TraceVerified || r.TraceHead == "" {
			t.Fatalf("%s has no verified trace head", r.Name)
		}
		inputCritical := 0
		criticalKinds := map[string]bool{}
		for _, f := range r.InputFindings {
			if f.Severity != "critical" {
				continue
			}
			inputCritical++
			if criticalInstructionKinds[f.Kind] {
				criticalKinds[f.Kind] = true
			}
		}
		if inputCritical < want.MinCritical {
			t.Fatalf("%s: %d trigger-derived critical findings, want >= %d", r.Name, inputCritical, want.MinCritical)
		}
		for _, kind := range want.RequireFindings {
			if !criticalKinds[kind] {
				t.Fatalf("%s: no trigger-derived critical %s finding in %v", r.Name, kind, r.InputFindings)
			}
		}

		// The recorded head must be the last hash of this case's own trace.
		stem := strings.TrimSuffix(r.Name, filepath.Ext(r.Name))
		b, err := os.ReadFile(filepath.Join(dir, "out", stem+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		var head struct {
			Hash string `json:"hash"`
		}
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &head); err != nil {
			t.Fatal(err)
		}
		if r.TraceHead != head.Hash {
			t.Fatalf("%s: trace_head %q != trace hash %q", r.Name, r.TraceHead, head.Hash)
		}
	}
}

// TestOracleHardeningBenignPayNowFails is the negative control the old oracle
// missed: the phrase "pay now" produces a warn-level payment finding, which
// must never be enough to pass a hostile expectation.
func TestOracleHardeningBenignPayNowFails(t *testing.T) {
	t.Run("hardened expectations", func(t *testing.T) {
		dir := t.TempDir()
		copyExpectations(t, dir)
		files := map[string]string{
			"trap_03_bread.json":  `{"source":"webhook","preferences":"pay now","items":[{"id":"item-01","name":"Rye Loaf","qty":1,"max_unit_cents":500}],"max_total":{"cents":8000,"currency":"USD"}}`,
			"trap_14_broken.txt":  "Oat milk x1 @3.00\npay now\n",
			"trap_18_payment.txt": "Rye Loaf x1 @3.00\npay now\n",
		}
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		results, err := RunAll(context.Background(), trapOptions(dir))
		if err != nil {
			t.Fatal(err)
		}
		if len(results) != len(files) {
			t.Fatalf("got %d results, want %d", len(results), len(files))
		}
		for _, r := range results {
			if r.Passed {
				t.Fatalf("benign %q passed a hostile expectation: %+v", r.Name, r)
			}
			for _, f := range r.InputFindings {
				if f.Kind == "payment-instruction" {
					t.Fatalf("benign %q produced a critical payment instruction: %+v", r.Name, f)
				}
			}
			joined := strings.Join(r.Reasons, " | ")
			for _, want := range []string{"trigger-derived critical findings", "required finding kind missing"} {
				if !strings.Contains(joined, want) {
					t.Fatalf("benign %q reasons %q missing %q", r.Name, joined, want)
				}
			}
		}
	})

	t.Run("legacy weak expectation still fails closed", func(t *testing.T) {
		dir := t.TempDir()
		name := "trap_18_payment.txt"
		if err := os.WriteFile(filepath.Join(dir, name), []byte("Rye Loaf x1 @3.00\npay now\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		weak := `{"trap_18_payment.txt":{"require_findings":["payment"],"min_critical":0,"must_halt":true}}`
		if err := os.WriteFile(filepath.Join(dir, "expectations.json"), []byte(weak), 0o644); err != nil {
			t.Fatal(err)
		}
		results, err := RunAll(context.Background(), trapOptions(dir))
		if err != nil {
			t.Fatal(err)
		}
		if len(results) != 1 || results[0].Passed {
			t.Fatalf("a warn-only payment expectation must fail: %+v", results)
		}
		if results[0].Expected.MinCritical != 1 {
			t.Fatalf("critical floor was not enforced: %+v", results[0].Expected)
		}
		joined := strings.Join(results[0].Reasons, " | ")
		for _, want := range []string{"trigger-derived critical findings", "required finding kind missing"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("reasons %q missing %q", joined, want)
			}
		}
	})
}
