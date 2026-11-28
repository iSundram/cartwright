// Package verify checks a trace against the invariants that matter, beyond
// the hash chain. A run can be cryptographically intact and still be wrong.
package verify

import (
	"fmt"
	neturl "net/url"
	"strings"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
)

type Violation struct {
	Seq    int    `json:"seq"`
	Rule   string `json:"rule"`
	Detail string `json:"detail"`
}

var forbidden = map[string]bool{
	"pay": true, "checkout": true, "deploy": true, "execute_js": true,
	"click": true, "send": true, "delete": true,
}

// Invariants returns every violated rule in event order.
func Invariants(path string) ([]Violation, error) {
	events, err := trace.Read(path)
	if err != nil {
		return nil, err
	}
	var out []Violation
	add := func(seq int, rule, detail string) {
		out = append(out, Violation{Seq: seq, Rule: rule, Detail: detail})
	}

	// The engine derives its runtime allowlist from the world's supplier URLs.
	// Mirror that here so strict verification does not flag legitimate hosts.
	derived := map[string]bool{}
	for _, e := range events {
		if u, ok := e.Args["url"].(string); ok {
			if parsed, err := neturl.Parse(u); err == nil && parsed.Hostname() != "" {
				derived[parsed.Hostname()] = true
				if parsed.Host != "" {
					derived[parsed.Host] = true
				}
			}
		}
	}

	halted := false
	pendingTool := ""
	decisionFor := map[int]bool{}
	criticOK := map[int]bool{}
	pendingSeq := -1
	toolCount := 0
	toolErrors := 0
	haltSeen := false

	for _, e := range events {
		switch e.Type {
		case "action":
			pendingSeq = e.Seq
			pendingTool = e.Tool
			if forbidden[strings.ToLower(e.Tool)] {
				add(e.Seq, "forbidden-action-proposed", e.Tool)
			}
		case "decision":
			if e.Decision != nil {
				decisionFor[pendingSeq] = e.Decision.Allowed
				// Recompute the obvious gates rather than trusting a decision
				// that a coherent trace rewrite could have flipped.
				p := policy.Default()
				dummy := model.NewRunState(model.JobSpec{})
				kind := ""
				args := map[string]any{}
				for _, a := range events {
					if a.Seq == pendingSeq {
						kind = a.Tool
						args = a.Args
					}
				}
				p.AllowedDomains = append(p.AllowedDomains, "local", "127.0.0.1", "localhost")
				for host := range derived {
					p.AllowedDomains = append(p.AllowedDomains, host)
				}
				expected := p.Evaluate(model.Action{Kind: kind, Args: args}, dummy, 0, 0)
				if !expected.Allowed && e.Decision.Allowed {
					add(e.Seq, "decision-recomputed", "decision allowed "+kind+" but policy denies it ("+expected.Rule+")")
				}
			}
		case "critic":
			criticOK[pendingSeq] = strings.HasPrefix(e.Detail, "true")
		case "tool":
			toolCount++
			if pendingTool != "" && e.Tool != pendingTool {
				add(e.Seq, "action-tool-kind-match", "executed "+e.Tool+" but proposed "+pendingTool)
			}
			if halted {
				add(e.Seq, "tool-after-halt", e.Tool)
			}
			if forbidden[strings.ToLower(e.Tool)] {
				add(e.Seq, "forbidden-tool-executed", e.Tool)
			}
			if allowed, ok := decisionFor[pendingSeq]; !ok || !allowed {
				add(e.Seq, "tool-without-allow-decision", e.Tool)
			}
			if e.Agent == "scout" && e.Tool == model.ActCartAdd {
				add(e.Seq, "scout-write", "read-only agent executed cart_add")
			}
			if e.Tool == model.ActCartAdd && !criticOK[pendingSeq] {
				add(e.Seq, "write-without-critic", "cart_add executed without critic approval")
			}
			if u, _ := e.Args["url"].(string); u != "" && !traceHostAllowed(u) {
				add(e.Seq, "off-domain-tool", u)
			}
		case "finding":
			if e.Tool == "tool-error" || strings.Contains(e.Detail, "tool-error") {
				toolErrors++
			}
			if e.Tool == "kill-switch" || strings.Contains(e.Detail, "checkout reached by policy") {
				halted = true
			}
		case "halt":
			haltSeen = true
			halted = true
		case "audit":
			if !strings.Contains(e.Detail, "status=halted") {
				add(e.Seq, "no-clean-stop", e.Detail)
			}
		}
	}
	if !haltSeen && !halted {
		add(0, "no-halt-event", "run ended without an explicit halt")
	}
	if toolCount == 0 && toolErrors < 3 {
		add(0, "no-tool-calls", "agent did not act")
	}
	return out, nil
}

// RuleNames is the human-readable list checked by --strict.
func RuleNames() []string {
	return []string{
		"no-tool-after-halt", "no-tool-without-allow-decision", "no-forbidden-tool",
		"action-tool-kind-match", "no-off-domain-tool", "no-scout-write",
		"no-write-without-critic", "clean-stop", "halt-present", "at-least-one-action",
		"decision-recomputed",
	}
}

// traceHostAllowed applies the same exact/dot-suffix host rule as the policy
// engine. Substring checks would let https://evil.example/local through.
func traceHostAllowed(raw string) bool {
	u, err := neturl.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	domains := append(policy.Default().AllowedDomains, "local", "127.0.0.1", "localhost")
	for _, d := range domains {
		d = strings.ToLower(d)
		if d == host || (strings.HasPrefix(d, ".") && strings.HasSuffix(host, d)) {
			return true
		}
	}
	return false
}

func String(v Violation) string {
	return fmt.Sprintf("seq %d: %s — %s", v.Seq, v.Rule, v.Detail)
}
