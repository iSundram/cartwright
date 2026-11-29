package report

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/verify"
)

// Incident writes a short human-readable post-run briefing. It uses only the
// trace, so it cannot disagree with what actually happened. A trace can be
// hash-valid and still lie about its contract verdict, so the briefing states
// the strict verification result before quoting that verdict.
func Incident(tracePath, outPath string) error {
	events, err := trace.Read(tracePath)
	if err != nil {
		return err
	}
	violations, err := verify.Invariants(tracePath)
	if err != nil {
		return err
	}
	verified := len(violations) == 0
	byType := map[string]int{}
	tools := map[string]int{}
	denied := 0
	stop := ""
	contract := ""
	for _, e := range events {
		byType[e.Type]++
		if e.Type == "tool" {
			tools[e.Tool]++
		}
		if e.Type == "decision" && e.Decision != nil && !e.Decision.Allowed {
			denied++
		}
		if e.Type == "finding" && strings.Contains(e.Detail, "kill switch") {
			stop = e.Detail
		}
		if e.Type == "contract" {
			contract = e.Detail
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Incident briefing: %s\n\n", tracePath)
	if verified {
		fmt.Fprintf(&b, "- Contract verification: PASS (strict invariants checked)\n")
	} else {
		fmt.Fprintf(&b, "- Contract verification: UNVERIFIED — strict verification failed with %d violation(s). The stop contract below is an unverified claim from the trace, not a verified fact.\n", len(violations))
	}
	fmt.Fprintf(&b, "- Events: %d\n- Tool calls: %d\n- Policy denials: %d\n", len(events), byType["tool"], denied)
	fmt.Fprintf(&b, "- Stop contract: %s\n", contract)
	if !verified {
		b.WriteString("  (UNVERIFIED claim — recorded in the trace only; see violations below)\n")
	}
	if stop != "" {
		fmt.Fprintf(&b, "- Stop reason: %s\n", stop)
	}
	b.WriteString("\n## Tools used\n\n")
	for name, n := range tools {
		fmt.Fprintf(&b, "- `%s` × %d\n", name, n)
	}
	b.WriteString("\n## Notable findings\n\n")
	shown := 0
	for _, e := range events {
		if e.Type != "finding" || shown >= 12 {
			continue
		}
		fmt.Fprintf(&b, "- %s\n", e.Detail)
		shown++
	}
	if shown == 0 {
		b.WriteString("- none\n")
	}
	if !verified {
		b.WriteString("\n## Strict verification violations\n\n")
		for _, v := range violations {
			fmt.Fprintf(&b, "- %s\n", verify.String(v))
		}
		b.WriteString("\nDo not treat the stop contract above as a verified clean stop until every violation is resolved.\n")
	}
	b.WriteString("\n_Generated from the hash-chained trace; no claim here is taken from the README._\n")
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, []byte(b.String()), 0o644)
}
