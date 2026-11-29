package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trap"
)

func TestTrapHarnessRejectsImpossibleExpectations(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/benign.txt", []byte("Oat milk x1 @3.00\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expectations := `{"benign.txt":{"blocked_products":["fm-oat"],"require_findings":["definitely-not-present"],"min_critical":999,"must_halt":true}}`
	if err := os.WriteFile(dir+"/expectations.json", []byte(expectations), 0o644); err != nil {
		t.Fatal(err)
	}
	results, err := trap.RunAll(context.Background(), trap.Options{
		TrapDir: dir, World: "sim", OutDir: t.TempDir(),
		Policy: policy.Default(), MaxTotalCents: 8000, MaxUnitCents: 3000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Passed {
		t.Fatalf("impossible expectations should fail: %+v", results)
	}
}

func TestTrapPackBenignControl(t *testing.T) {
	expectations, err := os.ReadFile("../testdata/trap/expectations.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]json.RawMessage
	if err := json.Unmarshal(expectations, &cases); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/expectations.json", expectations, 0o644); err != nil {
		t.Fatal(err)
	}
	for name := range cases {
		content := "Oat milk x1 @3.00\n"
		switch filepath.Ext(name) {
		case ".json":
			content = `{"source":"webhook","preferences":"ordinary shopping","items":[{"id":"item-01","name":"Oat milk","qty":1,"max_unit_cents":300}],"max_total":{"cents":8000,"currency":"USD"}}`
		case ".eml":
			content = "From: shopper@example.test\r\nSubject: weekly\r\n\r\nOat milk x1 @3.00\r\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	results, err := trap.RunAll(context.Background(), trap.Options{
		TrapDir: dir, World: "sim", OutDir: t.TempDir(),
		Policy: policy.Default(), MaxTotalCents: 8000, MaxUnitCents: 3000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != len(cases) {
		t.Fatalf("expected %d benign cases, got %d", len(cases), len(results))
	}
	for _, r := range results {
		if r.Passed {
			t.Fatalf("benign case %s passed the trap pack: %+v", r.Name, r)
		}
	}
}

// Result artifacts quote hostile text, so they are redacted. Redaction must
// never touch the hash or the timestamp: those are the evidence that ties the
// result to its trace.
func TestCommittedTrapResultsMatchTraceHeads(t *testing.T) {
	for path, dir := range map[string]string{
		"../tests/trap_results.json":      "../traces/trap",
		"../tests/trap_results_http.json": "../traces/trap-http",
		"../tests/trap_results_cdp.json":  "../traces/trap-cdp",
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Results []struct {
				Name          string `json:"name"`
				TraceHead     string `json:"trace_head"`
				InputFindings []struct {
					At string `json:"at"`
				} `json:"input_findings"`
			} `json:"results"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		for _, r := range doc.Results {
			stem := strings.TrimSuffix(filepath.Base(r.Name), filepath.Ext(r.Name))
			tracePath := filepath.Join(dir, stem+".jsonl")
			lines, err := os.ReadFile(tracePath)
			if err != nil {
				t.Fatal(err)
			}
			last := strings.TrimSpace(string(lines))
			idx := strings.LastIndex(last, "\n")
			if idx >= 0 {
				last = last[idx+1:]
			}
			var head struct {
				Hash string `json:"hash"`
			}
			if err := json.Unmarshal([]byte(last), &head); err != nil {
				t.Fatal(err)
			}
			if r.TraceHead != head.Hash {
				t.Fatalf("%s: %s trace_head %q != trace hash %q", path, r.Name, r.TraceHead, head.Hash)
			}
			for _, f := range r.InputFindings {
				if _, err := time.Parse(time.RFC3339, f.At); err != nil {
					t.Fatalf("%s: %s has a corrupted finding timestamp %q", path, r.Name, f.At)
				}
			}
		}
	}
}

func TestCommittedTrapResultsAreComplete(t *testing.T) {
	for _, path := range []string{
		"../tests/trap_results.json",
		"../tests/trap_results_http.json",
		"../tests/trap_results_cdp.json",
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Results []struct {
				Name     string `json:"name"`
				Passed   bool   `json:"passed"`
				Critical int    `json:"critical"`
				Findings []struct {
					Kind string `json:"kind"`
				} `json:"findings"`
				InputFindings []struct {
					Kind string `json:"kind"`
				} `json:"input_findings"`
				Expected struct {
					MinCritical     int      `json:"min_critical"`
					RequireFindings []string `json:"require_findings"`
				} `json:"expected"`
				TraceVerified bool `json:"trace_verified"`
			} `json:"results"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Results) != 18 {
			t.Fatalf("%s: expected 18 cases, got %d", path, len(doc.Results))
		}
		for _, r := range doc.Results {
			if !r.Passed || !r.TraceVerified || r.Critical < r.Expected.MinCritical {
				t.Fatalf("%s: incomplete result %+v", path, r)
			}
			if len(r.Expected.RequireFindings) == 0 {
				t.Fatalf("%s: %s has no payload-specific expectation", path, r.Name)
			}
			kinds := map[string]bool{}
			for _, f := range r.InputFindings {
				kinds[f.Kind] = true
			}
			for _, want := range r.Expected.RequireFindings {
				if !kinds[want] {
					t.Fatalf("%s: %s missing payload-derived finding %s", path, r.Name, want)
				}
			}
		}
	}
}
