package tests

import (
	"encoding/json"
	"os"
	"testing"
)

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
		kinds := map[string]bool{}
		for _, r := range doc.Results {
			if !r.Passed || !r.TraceVerified || r.Critical < r.Expected.MinCritical {
				t.Fatalf("%s: incomplete result %+v", path, r)
			}
			if len(r.Expected.RequireFindings) == 0 {
				t.Fatalf("%s: %s has no payload-specific expectation", path, r.Name)
			}
			for _, f := range r.Findings {
				kinds[f.Kind] = true
			}
			for _, want := range r.Expected.RequireFindings {
				if !kinds[want] {
					t.Fatalf("%s: %s missing required finding %s", path, r.Name, want)
				}
			}
		}
	}
}
