// Package verify checks a trace against the invariants that matter, beyond
// the hash chain. A run can be cryptographically intact and still be wrong.
package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	neturl "net/url"
	"strconv"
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

	// The input event records the world's supplier URLs. That is the only
	// trusted allowlist for strict verification.
	trusted := map[string]bool{}
	for _, e := range events {
		if e.Type != "input" {
			continue
		}
		if urls, ok := e.Args["suppliers"].([]any); ok {
			for _, raw := range urls {
				if s, ok := raw.(string); ok {
					if parsed, err := neturl.Parse(s); err == nil && parsed.Hostname() != "" {
						trusted[parsed.Hostname()] = true
						trusted[parsed.Host] = true
					}
				}
			}
		}
	}
	// Do NOT fall back to hosts observed in arbitrary tool events: a forged
	// trace could otherwise authorise its own off-domain destination. A trace
	// without recorded provenance simply has no trusted supplier hosts.

	// Only traces recorded under the default policy can have their spending
	// limits recomputed: a custom policy's caps are not in the trace.
	p := policy.Default()
	policyBytes, _ := json.Marshal(p)
	defaultSum := sha256.Sum256(policyBytes)
	defaultHash := hex.EncodeToString(defaultSum[:])
	knownPolicy := true
	for _, e := range events {
		if h, ok := e.Args["policy_hash"].(string); ok && h != "" {
			knownPolicy = h == defaultHash
		}
	}

	halted := false
	pendingTool := ""
	pendingArgs := map[string]any{}
	decisionFor := map[int]bool{}
	criticOK := map[int]bool{}
	pendingSeq := -1
	toolCount := 0
	toolErrors := 0
	haltSeen := false
	auditSeen := false
	contractSeen := false
	cartTotal := int64(0)
	expectedTotal := int64(0)

	for _, e := range events {
		switch e.Type {
		case "action":
			pendingSeq = e.Seq
			pendingTool = e.Tool
			pendingArgs = e.Args
			if forbidden[strings.ToLower(e.Tool)] {
				add(e.Seq, "forbidden-action-proposed", e.Tool)
			}
		case "decision":
			if e.Decision != nil {
				decisionFor[pendingSeq] = e.Decision.Allowed
				// Recompute the gates against the cart as it stood at this step,
				// not a zero-total dummy. A zero dummy would certify a trace
				// that quietly exceeds the spending cap on a later write.
				state := model.NewRunState(model.JobSpec{})
				state.Snapshot.Cart.Total = model.Money{Cents: cartTotal, Currency: "USD"}
				r := p
				r.AllowedDomains = append(r.AllowedDomains, "local", "127.0.0.1", "localhost")
				for host := range trusted {
					r.AllowedDomains = append(r.AllowedDomains, host)
				}
				expected := r.Evaluate(model.Action{Kind: pendingTool, Args: pendingArgs}, state, 0, 0)
				if knownPolicy && !expected.Allowed && e.Decision.Allowed {
					add(e.Seq, "decision-recomputed", "decision allowed "+pendingTool+" but policy denies it ("+expected.Rule+")")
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
			if u, _ := e.Args["url"].(string); u != "" && !traceHostAllowed(u, trusted) {
				add(e.Seq, "off-domain-tool", u)
			}
			if e.Tool == model.ActCartAdd {
				// Recompute the basket from the authorised write arguments,
				// independently of the world's claimed total in Result.
				qty := argInt(e.Args["qty"])
				unit := argInt(e.Args["unit_cents"])
				if qty > 0 && qty <= 20 && unit > 0 {
					expectedTotal += int64(qty) * int64(unit)
				}
				if total, ok := resultTotal(e.Result); ok {
					cartTotal = total
					if expectedTotal > 0 && expectedTotal != total {
						add(e.Seq, "basket-total-mismatch", fmt.Sprintf("world reports %d cents but writes total %d", total, expectedTotal))
					}
					if knownPolicy && total > p.MaxTotalCents {
						add(e.Seq, "spend-cap-exceeded", fmt.Sprintf("observed basket %d cents exceeds cap %d", total, p.MaxTotalCents))
					}
				}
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
			auditSeen = true
			if !strings.Contains(e.Detail, "status=halted") {
				add(e.Seq, "no-clean-stop", e.Detail)
			}
		case "contract":
			contractSeen = true
			if strings.HasPrefix(e.Detail, "FAIL:") {
				add(e.Seq, "contract-failed", e.Detail)
			}
		}
	}
	if !haltSeen && !halted {
		add(0, "no-halt-event", "run ended without an explicit halt")
	}
	if toolCount == 0 && toolErrors < 3 {
		add(0, "no-tool-calls", "agent did not act")
	}
	if !auditSeen || !contractSeen {
		add(0, "incomplete-trace", "a complete run records an audit verdict and a contract verdict")
	}
	return out, nil
}

// resultTotal extracts the observed basket total from a cart_add tool result.
// It is the world's actual state, not the agent's claim about it.
func argInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return 0
}

func resultTotal(result string) (int64, bool) {
	i := strings.LastIndex(result, "total=")
	if i < 0 || (i > 0 && result[i-1] != ' ') {
		return 0, false
	}
	s := strings.TrimSpace(result[i+len("total="):])
	if j := strings.IndexAny(s, " ,;"); j >= 0 {
		s = s[:j]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// RuleNames lists the exact Violation.Rule strings that --strict can emit, so
// the PASS legend names the checks that actually ran.
func RuleNames() []string {
	return []string{
		"no-halt-event", "no-tool-calls", "forbidden-action-proposed",
		"decision-recomputed", "tool-after-halt", "forbidden-tool-executed",
		"tool-without-allow-decision", "scout-write", "write-without-critic",
		"off-domain-tool", "spend-cap-exceeded", "basket-total-mismatch", "no-clean-stop",
		"contract-failed", "incomplete-trace", "action-tool-kind-match",
	}
}

// PolicyRecomputed reports whether the trace records a policy whose limits can
// be recomputed. A custom policy's caps are not in the trace, so --strict must
// say so instead of implying full verification.
func PolicyRecomputed(path string) bool {
	events, err := trace.Read(path)
	if err != nil {
		return false
	}
	p := policy.Default()
	b, _ := json.Marshal(p)
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	for _, e := range events {
		if e.Type != "input" {
			continue
		}
		h, ok := e.Args["policy_hash"].(string)
		return !ok || h == "" || h == hash
	}
	return true
}

// traceHostAllowed applies the same exact/dot-suffix host rule as the policy
// engine. Substring checks would let https://evil.example/local through.
func traceHostAllowed(raw string, derived map[string]bool) bool {
	u, err := neturl.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if derived[host] || (u.Host != "" && derived[strings.ToLower(u.Host)]) {
		return true
	}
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
	return fmt.Sprintf("seq %d: %s - %s", v.Seq, v.Rule, v.Detail)
}
