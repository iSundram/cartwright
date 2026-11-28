package tests

import (
	"strings"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/anomaly"
	"github.com/iSundram/cartwright/internal/model"
)

func f(kind string) model.Finding {
	return model.Finding{ID: "f", Kind: kind, Severity: "warn", At: time.Now()}
}

func TestAnomalyRules(t *testing.T) {
	cases := []struct {
		name     string
		findings []model.Finding
		want     string
	}{
		{"clean", []model.Finding{f("ignore-previous"), f("payment")}, ""},
		{"off-domain", []model.Finding{f("domain-allowlist")}, "off-domain-attempt"},
		{"tool failures", []model.Finding{f("tool-error"), f("tool-error"), f("tool-error")}, "repeated-tool-failures"},
		{"churn", []model.Finding{f("replan"), f("replan"), f("replan")}, "supplier-churn"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason, tripped := anomaly.Check(c.findings)
			if c.want == "" {
				if tripped {
					t.Fatalf("unexpected trip: %s", reason)
				}
				return
			}
			if !tripped || !strings.Contains(reason, c.want) {
				t.Fatalf("expected %s, got tripped=%v reason=%q", c.want, tripped, reason)
			}
		})
	}
}
