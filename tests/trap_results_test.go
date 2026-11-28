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
				Expected struct {
					MinCritical int `json:"min_critical"`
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
		}
	}
}
