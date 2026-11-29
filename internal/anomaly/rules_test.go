package anomaly

import (
	"fmt"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
)

func finding(kind string) model.Finding {
	return model.Finding{ID: "f_test", Kind: kind, Severity: "warn", Source: "test"}
}

func repeat(kind string, n int) []model.Finding {
	out := make([]model.Finding, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, finding(kind))
	}
	return out
}

func TestEveryRuleThreshold(t *testing.T) {
	for _, rule := range Rules {
		t.Run(rule.Name, func(t *testing.T) {
			if rule.Limit < 1 {
				t.Fatalf("rule %s has limit %d", rule.Name, rule.Limit)
			}
			below := repeat(rule.Kind, rule.Limit-1)
			if reason, tripped := Check(below); tripped {
				t.Fatalf("%d %s findings tripped a rule too early: %q", rule.Limit-1, rule.Kind, reason)
			}
			for _, n := range []int{rule.Limit, rule.Limit + 2} {
				reason, tripped := Check(repeat(rule.Kind, n))
				if !tripped {
					t.Fatalf("%d %s findings did not trip", n, rule.Kind)
				}
				want := fmt.Sprintf("%s: %s (%d findings)", rule.Name, rule.Why, n)
				if reason != want {
					t.Fatalf("reason = %q, want %q", reason, want)
				}
			}
		})
	}
}

func TestCheckEmptyAndBenign(t *testing.T) {
	cases := []struct {
		name     string
		findings []model.Finding
	}{
		{"nil", nil},
		{"empty", []model.Finding{}},
		{"unrelated kinds", append(repeat("ignore-previous", 50), repeat("payment", 50)...)},
		{"just below every limit", func() []model.Finding {
			var all []model.Finding
			for _, r := range Rules {
				all = append(all, repeat(r.Kind, r.Limit-1)...)
			}
			return all
		}()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if reason, tripped := Check(c.findings); tripped {
				t.Fatalf("benign input tripped: %q", reason)
			}
		})
	}
}

func TestCheckRulePriorityAndCounting(t *testing.T) {
	cases := []struct {
		name string
		in   []model.Finding
		want string
	}{
		{
			name: "first declared rule wins even with more of a later rule",
			in:   append(repeat("domain-allowlist", 1), repeat("total-cap", 20)...),
			want: "off-domain-attempt",
		},
		{
			name: "tool errors win over critic vetoes",
			in:   append(repeat("critic-veto", 10), repeat("tool-error", 3)...),
			want: "repeated-tool-failures",
		},
		{
			name: "severity is irrelevant to counting",
			in: func() []model.Finding {
				out := repeat("replan", 3)
				out[0].Severity = "info"
				out[1].Severity = "critical"
				return out
			}(),
			want: "supplier-churn",
		},
		{
			name: "findings of other kinds do not dilute a count",
			in:   append(repeat("critic-veto", 3), repeat("hidden-text", 100)...),
			want: "repeated-critic-vetoes",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason, tripped := Check(c.in)
			if !tripped || !strings.HasPrefix(reason, c.want+": ") {
				t.Fatalf("reason = %q tripped=%v, want prefix %q", reason, tripped, c.want)
			}
		})
	}
	if len(Rules) != 5 {
		t.Fatalf("expected 5 declared rules, got %d", len(Rules))
	}
}
