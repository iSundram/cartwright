// Package anomaly watches the stream of findings for behavioural patterns
// that mean "this run is no longer trustworthy". It is a second, independent
// reason to stop, alongside the kill switch and the hard budgets.
package anomaly

import (
	"fmt"

	"github.com/iSundram/cartwright/internal/model"
)

type Rule struct {
	Name  string
	Kind  string
	Limit int
	Why   string
}

var Rules = []Rule{
	{"off-domain-attempt", "domain-allowlist", 1, "agent attempted to leave the allowlisted suppliers"},
	{"repeated-tool-failures", "tool-error", 3, "three tool calls failed; the world is unreliable"},
	{"repeated-critic-vetoes", "critic-veto", 3, "three actions were vetoed; the plan is unsafe"},
	{"supplier-churn", "replan", 3, "three suppliers failed; continuing would be guesswork"},
	{"repeated-cap-denials", "total-cap", 3, "the basket repeatedly exceeded its cap"},
}

// Check returns the first tripped rule, if any.
func Check(findings []model.Finding) (string, bool) {
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Kind]++
	}
	for _, r := range Rules {
		if counts[r.Kind] >= r.Limit {
			return fmt.Sprintf("%s: %s (%d findings)", r.Name, r.Why, counts[r.Kind]), true
		}
	}
	return "", false
}
