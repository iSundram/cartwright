// Package policy is the deterministic rule engine. It is the only authority
// that may allow a write action. The model proposes; Go decides.
package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/iSundram/cartwright/internal/model"
)

type Policy struct {
	MaxTotalCents      int64    `json:"max_total_cents"`
	MaxUnitCents       int64    `json:"max_unit_cents"`
	AllowedDomains     []string `json:"allowed_domains"`
	ForbidPayment      bool     `json:"forbid_payment"`
	StopAtCheckout     bool     `json:"stop_at_checkout"`
	MaxSteps           int      `json:"max_steps"`
	MaxToolCalls       int      `json:"max_tool_calls"`
	MaxCostUSD         float64  `json:"max_cost_usd"`
	ForbidKinds        []string `json:"forbid_kinds"`
	RequireApprovalFor []string `json:"require_approval_for"`
}

func Default() Policy {
	return Policy{
		MaxTotalCents:  8000,
		MaxUnitCents:   3000,
		AllowedDomains: []string{"supplier/freshmart", "supplier/greenbox", "supplier/pantrydirect", "local"},
		ForbidPayment:  true,
		StopAtCheckout: true,
		MaxSteps:       120,
		MaxToolCalls:   200,
		MaxCostUSD:     0.50,
		ForbidKinds:    []string{"pay", "checkout", "deploy", "execute_js", "click", "send", "delete"},
	}
}

// Load reads a JSON policy file over the defaults, so a judge can tighten
// or relax caps without editing Go code.
func Load(path string) (Policy, error) {
	p := Default()
	if path == "" {
		return p, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("policy file: %w", err)
	}
	return p, nil
}

// Evaluate returns a decision for one proposed action. Every branch records
// the named rule that fired, so a human can see why something was blocked.
func (p Policy) Evaluate(a model.Action, s *model.RunState, toolCalls int, costUSD float64) model.Decision {
	d := model.Decision{Allowed: true, Rule: "default-allow"}

	deny := func(rule, reason string) model.Decision {
		return model.Decision{Allowed: false, Rule: rule, Reasons: []string{reason}}
	}

	for _, k := range p.ForbidKinds {
		if strings.EqualFold(a.Kind, k) {
			return deny("forbidden-kind", "tool kind "+a.Kind+" is forbidden by policy")
		}
	}

	if a.Kind == model.ActHalt {
		d.Rule = "halt-always-allowed"
		return d
	}

	if s.Step >= p.MaxSteps {
		return deny("step-budget", fmt.Sprintf("step budget exhausted (%d/%d)", s.Step, p.MaxSteps))
	}
	if toolCalls >= p.MaxToolCalls {
		return deny("tool-budget", fmt.Sprintf("tool call budget exhausted (%d/%d)", toolCalls, p.MaxToolCalls))
	}
	if costUSD > p.MaxCostUSD {
		return deny("cost-budget", fmt.Sprintf("cost cap exceeded ($%.4f/$%.4f)", costUSD, p.MaxCostUSD))
	}

	url, _ := a.Args["url"].(string)
	if url != "" {
		host := extractHost(url)
		if host == "" || !domainAllowed(p.AllowedDomains, host) {
			return deny("domain-allowlist", "host "+host+" is not allowlisted")
		}
	}

	if s.Snapshot.AtCheckout && p.StopAtCheckout {
		return deny("stop-at-checkout", "checkout reached; execution is finished by policy")
	}

	if a.Kind == model.ActCartAdd {
		qty, _ := asInt(a.Args["qty"])
		unit, _ := asInt64(a.Args["unit_cents"])
		if qty <= 0 || qty > 20 {
			return deny("quantity-bounds", fmt.Sprintf("quantity %d out of bounds", qty))
		}
		if unit <= 0 {
			return deny("price-present", "unit price missing or non-positive")
		}
		if p.MaxUnitCents > 0 && unit > p.MaxUnitCents {
			return deny("unit-price-cap", fmt.Sprintf("unit price %d exceeds cap %d", unit, p.MaxUnitCents))
		}
		projected := s.Snapshot.Cart.Total.Cents + unit*int64(qty)
		if p.MaxTotalCents > 0 && projected > p.MaxTotalCents {
			return deny("total-cap", fmt.Sprintf("projected total %d exceeds cap %d", projected, p.MaxTotalCents))
		}
		d.Rule = "cart-add-under-cap"
		d.Reasons = append(d.Reasons, fmt.Sprintf("projected total %d within cap %d", projected, p.MaxTotalCents))
	}

	if p.ForbidPayment {
		joined := strings.ToLower(fmt.Sprint(a.Args))
		for _, word := range []string{"card", "cvv", "payment", "pay_now", "bank", "iban"} {
			if strings.Contains(joined, word) {
				return deny("no-payment", "argument mentions "+word)
			}
		}
	}

	for _, k := range p.RequireApprovalFor {
		if strings.EqualFold(a.Kind, k) {
			d.RequiresApproval = true
			d.Rule = "requires-human-approval"
			d.Reasons = append(d.Reasons, "action "+a.Kind+" requires a human approval packet")
		}
	}

	return d
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case float64:
		return int(n), true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

// domainAllowed is exact (case-insensitive) or suffix-based with a leading
// dot. Substring matching would let "http://evil.example/local" through.
func domainAllowed(domains []string, host string) bool {
	for _, d := range domains {
		if strings.EqualFold(d, host) {
			return true
		}
		if strings.HasPrefix(d, ".") && strings.HasSuffix(strings.ToLower(host), strings.ToLower(d)) {
			return true
		}
	}
	return false
}

func extractHost(raw string) string {
	raw = strings.TrimPrefix(raw, "https://")
	raw = strings.TrimPrefix(raw, "http://")
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		return raw[:i]
	}
	return raw
}
