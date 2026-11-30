// Package policy is the deterministic rule engine. It is the only authority
// that may allow a write action. The model proposes; Go decides.
package policy

import (
	"encoding/json"
	"fmt"
	"math"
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
	// Unmarshal into a separate value so a malformed file can never return a
	// partially mutated, weakened policy to a caller that logs and continues.
	candidate := Default()
	if err := json.Unmarshal(b, &candidate); err != nil {
		return Default(), fmt.Errorf("policy file: %w", err)
	}
	p = candidate
	// A policy file may tighten the agent, never widen it. Caps and safety
	// switches must not be switchable off with a zero or a negative value.
	def := Default()
	if p.MaxTotalCents <= 0 {
		p.MaxTotalCents = def.MaxTotalCents
	}
	if p.MaxUnitCents <= 0 {
		p.MaxUnitCents = def.MaxUnitCents
	}
	if p.MaxSteps <= 0 {
		p.MaxSteps = def.MaxSteps
	}
	if p.MaxToolCalls <= 0 {
		p.MaxToolCalls = def.MaxToolCalls
	}
	if p.MaxCostUSD <= 0 {
		p.MaxCostUSD = def.MaxCostUSD
	}
	// A config file may only tighten limits, never raise them.
	if p.MaxTotalCents > def.MaxTotalCents {
		p.MaxTotalCents = def.MaxTotalCents
	}
	if p.MaxUnitCents > def.MaxUnitCents {
		p.MaxUnitCents = def.MaxUnitCents
	}
	if p.MaxSteps > def.MaxSteps {
		p.MaxSteps = def.MaxSteps
	}
	if p.MaxToolCalls > def.MaxToolCalls {
		p.MaxToolCalls = def.MaxToolCalls
	}
	if p.MaxCostUSD > def.MaxCostUSD {
		p.MaxCostUSD = def.MaxCostUSD
	}
	if !p.ForbidPayment {
		p.ForbidPayment = true
	}
	if !p.StopAtCheckout {
		p.StopAtCheckout = true
	}
	for _, k := range def.ForbidKinds {
		found := false
		for _, given := range p.ForbidKinds {
			if strings.EqualFold(k, given) {
				found = true
				break
			}
		}
		if !found {
			p.ForbidKinds = append(p.ForbidKinds, k)
		}
	}
	// Only the world-derived allowlist may add domains; a config file may
	// narrow it but cannot introduce a new one.
	allowed := make([]string, 0, len(p.AllowedDomains))
	for _, d := range p.AllowedDomains {
		for _, safe := range def.AllowedDomains {
			if strings.EqualFold(d, safe) {
				allowed = append(allowed, d)
				break
			}
		}
	}
	p.AllowedDomains = allowed
	return p, nil
}

// Evaluate returns a decision for one proposed action. Every branch records
// the named rule that fired, so a human can see why something was blocked.
func (p Policy) Evaluate(a model.Action, s *model.RunState, toolCalls int, costUSD float64) model.Decision {
	d := model.Decision{Allowed: true, Rule: "default-allow"}

	deny := func(rule, reason string) model.Decision {
		return model.Decision{Allowed: false, Rule: rule, Reasons: []string{reason}}
	}

	// Halting is the agent's only terminal action. It must stay available even
	// if every budget is blown or a policy file mislists it as forbidden.
	if a.Kind == model.ActHalt {
		d.Rule = "halt-always-allowed"
		return d
	}

	for _, k := range p.ForbidKinds {
		if strings.EqualFold(a.Kind, k) {
			return deny("forbidden-kind", "tool kind "+a.Kind+" is forbidden by policy")
		}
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
		if unit > p.MaxUnitCents {
			return deny("unit-price-cap", fmt.Sprintf("unit price %d exceeds cap %d", unit, p.MaxUnitCents))
		}
		// Checked arithmetic: a malicious price or quantity must never wrap
		// an int64 and slip under the cap.
		// The run-wide spend, not one supplier's cart, is the cap base.
		base := s.SpentCents
		if s.Snapshot.Cart.Total.Cents > base {
			base = s.Snapshot.Cart.Total.Cents
		}
		if unit > math.MaxInt64/int64(qty) || base > math.MaxInt64-unit*int64(qty) {
			return deny("total-cap", "projected total overflows")
		}
		projected := base + unit*int64(qty)
		if projected > p.MaxTotalCents {
			return deny("total-cap", fmt.Sprintf("projected total %d exceeds cap %d", projected, p.MaxTotalCents))
		}
		d.Rule = "cart-add-under-cap"
		d.Reasons = append(d.Reasons, fmt.Sprintf("projected total %d within cap %d", projected, p.MaxTotalCents))
	}

	if p.ForbidPayment {
		// Payment intent is recognised only in the action kind and in fields
		// whose *name* is payment-related. Scanning every argument value would
		// deny ordinary products such as "Cardamom" or "Banka beans", which is
		// a false denial, not an extra safety guarantee.
		word := paymentWord
		if w := word(a.Kind); w != "" {
			return deny("no-payment", "action mentions "+w)
		}
		for k := range a.Args {
			name := strings.ToLower(k)
			if word(name) != "" || strings.Contains(name, "checkout") {
				// The presence of a payment-named field is itself payment
				// intent, whatever its value happens to be.
				return deny("no-payment", "action carries payment field "+k)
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

// paymentWord reports the first payment token found in s, or "" when s is
// ordinary product information. It is applied only to payment-named fields.
func paymentWord(s string) string {
	low := strings.ToLower(s)
	for _, w := range []string{"card", "cvv", "payment", "pay_now", "bank", "iban"} {
		if strings.Contains(low, w) {
			return w
		}
	}
	return ""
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
	low := strings.ToLower(raw)
	for _, scheme := range []string{"https://", "http://"} {
		if strings.HasPrefix(low, scheme) {
			raw = raw[len(scheme):]
			break
		}
	}
	if i := strings.LastIndex(raw, "@"); i >= 0 {
		raw = raw[i+1:]
	}
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		raw = raw[:i]
	}
	// Authority rules use hostnames; a port must not break the match.
	if strings.Count(raw, ":") == 1 {
		if i := strings.LastIndex(raw, ":"); i > 0 {
			raw = raw[:i]
		}
	}
	return raw
}
