// Package report renders a trace as a self-contained HTML page a human can
// read without installing anything.
package report

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/iSundram/cartwright/internal/textutil"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/verify"
)

func HTML(tracePath, outPath string) error {
	events, err := trace.Read(tracePath)
	if err != nil {
		return err
	}
	// A hash-valid trace can still tell a false story. Check its behaviour
	// before rendering any of the verdicts it records: an unverified contract
	// claim must never be reported as a verified clean stop.
	violations, err := verify.Invariants(tracePath)
	if err != nil {
		return err
	}
	verified := len(violations) == 0
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><title>Cartwright audit</title>
<style>body{background:#0b0f14;color:#d6e2ee;font:13px ui-monospace,monospace;margin:0;padding:24px}
h1{font-size:20px;letter-spacing:.14em;color:#59d0ff}.sub{color:#6d8296;margin-bottom:20px}
.stats{display:flex;gap:12px;margin-bottom:24px}.card{border:1px solid #22303d;padding:12px;min-width:120px}
.k{color:#6d8296;font-size:11px}.v{font-size:18px}
table{width:100%;border-collapse:collapse}td,th{padding:4px 8px;border-bottom:1px solid #17222c;text-align:left;vertical-align:top}
th{color:#6d8296;position:sticky;top:0;background:#0b0f14}
.crit{color:#ff5c6c}.warn{color:#f0a860}.ok{color:#5fd68c}.hash{color:#4a6074;font-size:11px}
</style></head><body>`)
	fmt.Fprintf(&b, "<h1>Cartwright · audit report</h1><div class=\"sub\">%s · %d events · chain head %s</div>",
		html.EscapeString(tracePath), len(events), shortHash(lastHash(events)))

	if verified {
		b.WriteString(`<div class="card ok" style="margin-bottom:16px">STRICT VERIFICATION: PASS - the trace's audit and contract claims were checked.</div>`)
		b.WriteString(`<div class="card" style="margin-bottom:16px">No payment was made. Cartwright has no payment tool.</div>`)
	} else {
		fmt.Fprintf(&b, `<div class="card crit" style="margin-bottom:16px"><strong>UNVERIFIED TRACE — STRICT VERIFICATION FAILED (%d violation(s)).</strong> Audit and contract lines below are claims recorded in the trace, not verified facts.</div>`, len(violations))
		b.WriteString(`<ul style="margin:0 0 16px 18px">`)
		for _, v := range violations {
			fmt.Fprintf(&b, "<li>%s</li>", html.EscapeString(verify.String(v)))
		}
		b.WriteString(`</ul>`)
	}

	tools, decisions, critical, cost := 0, 0, 0, 0.0
	for _, e := range events {
		if e.Type == "tool" {
			tools++
		}
		if e.Type == "decision" {
			decisions++
		}
		if e.Type == "finding" && strings.Contains(strings.ToLower(e.Detail), "critical") {
			critical++
		}
		cost += e.CostUSD
	}
	fmt.Fprintf(&b, `<div class="stats">
<div class="card"><div class="k">EVENTS</div><div class="v">%d</div></div>
<div class="card"><div class="k">TOOL CALLS</div><div class="v">%d</div></div>
<div class="card"><div class="k">POLICY DECISIONS</div><div class="v">%d</div></div>
<div class="card"><div class="k">CRITICAL FINDING EVENTS</div><div class="v">%d</div></div>
<div class="card"><div class="k">MODEL COST</div><div class="v">$%.4f</div></div>
<div class="card"><div class="k">FINAL HASH</div><div class="v hash">%s</div></div>
</div>`, len(events), tools, decisions, critical, cost, shortHash(lastHash(events)))

	// A compact flow diagram: who acted, and how many events each produced.
	agents := []string{"planner", "llm-planner", "scout", "buyer", "policy", "critic", "firewall", "auditor", "engine"}
	counts := map[string]int{}
	for _, e := range events {
		counts[e.Agent]++
	}
	b.WriteString(`<h2 style="font-size:14px;color:#6d8296;margin:26px 0 8px">AGENT LANES</h2><div style="display:flex;gap:8px;flex-wrap:wrap;margin-bottom:24px">`)
	for _, a := range agents {
		if counts[a] == 0 {
			continue
		}
		fmt.Fprintf(&b, `<div class="card"><div class="k">%s</div><div class="v">%d</div></div>`, html.EscapeString(a), counts[a])
	}
	b.WriteString(`</div>`)

	b.WriteString(`<table><thead><tr><th>#</th><th>Type</th><th>Agent</th><th>Tool</th><th>Detail / decision</th><th>Taint</th><th>Hash</th></tr></thead><tbody>`)
	for _, e := range events {
		cls := ""
		if strings.Contains(strings.ToLower(e.Detail), "critical") || strings.Contains(e.Detail, "blocked") {
			cls = "crit"
		} else if e.Type == "decision" && e.Decision != nil && !e.Decision.Allowed {
			cls = "warn"
		} else if strings.Contains(e.Detail, "PASS") {
			cls = "ok"
		}
		detail := e.Detail
		if !verified && (e.Type == "contract" || e.Type == "audit") {
			// Keep the recorded wording visible for auditability, but make it
			// explicit that strict verification did not endorse the claim.
			detail = "UNVERIFIED CLAIM (recorded in the trace, not a verified verdict): " + detail
		}
		if e.Decision != nil {
			rule := "allow"
			if !e.Decision.Allowed {
				rule = "DENY"
			}
			detail = fmt.Sprintf("%s · %s/%s", detail, rule, e.Decision.Rule)
			if len(e.Decision.Reasons) > 0 {
				detail += " · " + e.Decision.Reasons[0]
			}
		}
		fmt.Fprintf(&b, `<tr class="%s"><td>%d</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td class="hash">%s</td></tr>`,
			cls, e.Seq, html.EscapeString(e.Type), html.EscapeString(e.Agent),
			html.EscapeString(e.Tool), html.EscapeString(detail),
			html.EscapeString(strings.Join(e.Taint, ",")), shortHash(e.Hash))
	}
	b.WriteString(`</tbody></table></body></html>`)
	return os.WriteFile(outPath, []byte(b.String()), 0o644)
}

func lastHash(events []trace.Event) string {
	if len(events) == 0 {
		return ""
	}
	return events[len(events)-1].Hash
}

func shortHash(s string) string { return textutil.Short(s, 12) }
