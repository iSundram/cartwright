package tests

import (
	"strings"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/voice"
)

func TestSpokenSummaryContainsStopStatement(t *testing.T) {
	s := model.NewRunState(model.JobSpec{ID: "job-test"})
	s.Status = model.StatusHalted
	s.Selections["item-01"] = model.TaintedSelection{Value: model.Selection{ItemID: "item-01"}}
	s.Snapshot.Cart.Total = model.Money{Cents: 1000, Currency: "USD"}
	s.Findings = append(s.Findings, model.Finding{Severity: "critical", At: time.Now()})
	summary := voice.Summary(s)
	for _, phrase := range []string{"halted", "USD10.00", "blocked 1 hostile", "No payment was made", "Nothing was sent"} {
		if !strings.Contains(summary, phrase) {
			t.Fatalf("summary missing %q: %s", phrase, summary)
		}
	}
}
