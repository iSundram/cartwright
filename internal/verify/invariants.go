// Package verify checks a trace against the invariants that matter, beyond
// the hash chain. A run can be cryptographically intact and still be wrong.
package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	neturl "net/url"
	"os"
	"sort"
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

// policyAuthority is the single source of truth for whether a trace records a
// policy whose decisions and spending caps can be recomputed. Both Invariants
// and PolicyRecomputed use it so the checks that ran and the PASS legend can
// never disagree.
//
// The input event is the only place a policy_hash may be recorded. A hash
// anywhere else is a conflict, not a later "correction": accepting one would
// let a forged event silently switch the authority from a known default to an
// unknown policy and disable every budget check.
type policyAuthority struct {
	inputCount        int
	firstInputSeq     int
	hash              string
	hasHash           bool
	conflictSeq       int
	duplicateInputSeq int
	unknownSeq        int
	recomputed        bool
}

func inspectPolicy(events []trace.Event) policyAuthority {
	p := policy.Default()
	b, _ := json.Marshal(p)
	sum := sha256.Sum256(b)
	defaultHash := hex.EncodeToString(sum[:])

	var a policyAuthority
	firstHash := ""
	for _, e := range events {
		if e.Type == "input" {
			a.inputCount++
			if a.inputCount == 1 {
				a.firstInputSeq = e.Seq
			}
			if a.inputCount > 1 && a.duplicateInputSeq == 0 {
				a.duplicateInputSeq = e.Seq
			}
		}
		h, ok := e.Args["policy_hash"].(string)
		if !ok || h == "" {
			continue
		}
		if e.Type == "input" && a.inputCount == 1 {
			a.hash = h
			a.hasHash = true
			firstHash = h
		} else if e.Type != "input" && a.conflictSeq == 0 {
			// A policy_hash outside the input event has no authority.
			a.conflictSeq = e.Seq
		}
		if firstHash != "" && h != firstHash && a.conflictSeq == 0 {
			a.conflictSeq = e.Seq
		}
	}
	// Traces without any recorded hash are verified against the default. A
	// custom policy, a duplicate input or a conflicting hash makes the policy
	// unknown, so policy-derived checks must not claim to have run.
	a.recomputed = a.conflictSeq == 0 && a.duplicateInputSeq == 0 &&
		(!a.hasHash || a.hash == defaultHash)
	if !a.recomputed {
		// Keep the evidence anchored to the event that made the policy
		// unverifiable, so --strict can point at it rather than seq 0.
		a.unknownSeq = a.conflictSeq
		if a.unknownSeq == 0 || (a.duplicateInputSeq > 0 && a.duplicateInputSeq < a.unknownSeq) {
			a.unknownSeq = a.duplicateInputSeq
		}
		if a.unknownSeq == 0 {
			a.unknownSeq = a.firstInputSeq
		}
	}
	return a
}

// trustFromInput derives the run's trust domain from the single authoritative
// input event. Only its suppliers are added to the shipped policy's domains;
// hosts observed elsewhere in the trace are never promoted to trusted.
func trustFromInput(events []trace.Event, add func(int, string, string)) map[string]bool {
	trusted := map[string]bool{}
	seenInput := false
	for _, e := range events {
		if e.Type != "input" {
			continue
		}
		if seenInput {
			// A second input event is a forgery (input-event-duplicate). It
			// must not be able to enlarge the trust domain it inherited.
			break
		}
		seenInput = true
		world, _ := e.Args["world"].(string)
		urls, _ := e.Args["suppliers"].([]any)
		for _, raw := range urls {
			s, ok := raw.(string)
			if !ok {
				continue
			}
			parsed, err := neturl.Parse(s)
			if err != nil || parsed.Hostname() == "" {
				continue
			}
			// The input event is a claim about the world, not an authority.
			// A supplier host outside the engine's policy allowlist cannot
			// enlarge the verifier's trust domain. Live sandbox worlds bind
			// their suppliers to loopback, which the engine derives from the
			// world itself; the sim world gets only "local" from the policy.
			if !supplierAllowed(s, world) {
				add(e.Seq, "supplier-input-off-domain",
					"input records supplier "+s+" outside the policy allowlist")
				continue
			}
			trusted[strings.ToLower(parsed.Hostname())] = true
			trusted[strings.ToLower(parsed.Host)] = true
		}
	}
	return trusted
}

// supplierAllowed reports whether a supplier URL recorded in the input event
// is within the engine's policy domain. Static allowlisting comes from the
// shipped policy only; localhost/127.0.0.1 are never trusted implicitly. A
// live http/cdp sandbox derives its allowlist from the very suppliers it
// exposes and binds them to loopback, so a loopback URL recorded with world
// http or cdp is world-derived rather than a hardcoded global exemption.
func supplierAllowed(raw, world string) bool {
	if traceHostAllowed(raw, nil) {
		return true
	}
	if world != "http" && world != "cdp" {
		return false
	}
	u, err := neturl.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// Invariants returns every violated rule in event order.
//
// A resumed run can optionally be checked against the trace it was resumed
// from: pass the prior trace path, or set CARTWRIGHT_PRIOR_TRACE. When no
// prior trace is supplied the provenance of a recorded checkpoint head cannot
// be established and that check is skipped rather than guessed.
func Invariants(path string, prior ...string) ([]Violation, error) {
	events, err := trace.Read(path)
	if err != nil {
		return nil, err
	}
	priorPath := ""
	explicitPrior := len(prior) > 0 && prior[0] != ""
	if explicitPrior {
		priorPath = prior[0]
	} else {
		priorPath = os.Getenv("CARTWRIGHT_PRIOR_TRACE")
	}
	priorHeads := map[string]bool{}
	if priorPath != "" {
		priorEvents, err := trace.Read(priorPath)
		if err != nil {
			// An explicitly supplied prior that cannot be read is a failed
			// provenance check; an ambient hint is treated as unavailable.
			if explicitPrior {
				return nil, fmt.Errorf("prior trace %s: %w", priorPath, err)
			}
		} else {
			// A checkpoint is written from a chain head that is a prefix of
			// the prior run's trace. The run may have continued after the
			// checkpoint, so every event hash is a legitimate head, not only
			// the final one.
			for _, e := range priorEvents {
				priorHeads[e.Hash] = true
			}
		}
	}
	var out []Violation
	add := func(seq int, rule, detail string) {
		out = append(out, Violation{Seq: seq, Rule: rule, Detail: detail})
	}

	// The single input event records the world's supplier URLs. That is the
	// only source of derived trust for strict verification. A duplicate input
	// event has already lost its authority and cannot add hosts here.
	trusted := trustFromInput(events, add)
	// Do NOT fall back to hosts observed in arbitrary tool events: a forged
	// trace could otherwise authorise its own off-domain destination. A trace
	// without recorded provenance simply has no trusted supplier hosts beyond
	// the sim world's "local" domain from the shipped policy.

	auth := inspectPolicy(events)
	knownPolicy := auth.recomputed
	if !knownPolicy {
		// A custom hash means the trace does not carry the caps that were
		// actually used. --strict must not print invariants_pass:true for a
		// run whose spending limits cannot be checked.
		add(auth.unknownSeq, "policy-unverifiable",
			"trace records an unverifiable policy; policy decisions and spending caps could not be recomputed")
	}
	if auth.duplicateInputSeq > 0 {
		add(auth.duplicateInputSeq, "input-event-duplicate", "more than one input event records the run's provenance")
	}
	if auth.conflictSeq > 0 {
		add(auth.conflictSeq, "policy-hash-conflict", "conflicting or misplaced policy_hash; policy-derived checks are unverifiable")
	}
	// A trace that writes to a basket or uses a URL has no way to establish
	// provenance without its input event. Such a run cannot be certified.
	if auth.inputCount == 0 {
		for _, e := range events {
			if e.Type != "tool" {
				continue
			}
			url, _ := e.Args["url"].(string)
			needsProvenance := e.Tool == model.ActCartAdd ||
				(url != "" && !traceHostAllowed(url, map[string]bool{}))
			if needsProvenance {
				add(0, "input-event-missing", "cart writes and non-default URLs need the input event that records trusted suppliers")
				break
			}
		}
	}

	p := policy.Default()

	halted := false
	pendingTool := ""
	pendingSeq := -1
	actionArgs := map[int]map[string]any{}
	decisionFor := map[int]bool{}
	decisionSeq := map[int]int{}
	consumedDecision := map[int]bool{}
	consumedCritic := map[int]bool{}
	consumedTool := map[int]bool{}
	criticOK := map[int]bool{}
	toolCount := 0
	toolErrors := 0
	actionCount := 0
	haltSeen := false
	haltEvidence := false
	haltActionSeq := 0
	haltDecisionOK := false
	haltToolOK := false
	checkoutClaimSeq := 0
	auditSeen := false
	contractSeen := false
	lastAudit := ""
	cartTotal := int64(0)
	expectedTotal := int64(0)
	supplierExpected := map[string]int64{}
	costUSD := 0.0
	costCapReported := false
	resumedRun := false
	findingCount := 0
	criticalCount := 0
	cartAddCount := 0

	haltBacked := func() bool {
		return haltActionSeq > 0 && haltDecisionOK && haltToolOK
	}

	// Cross-check what the terminal verdicts claim against what the trace
	// actually recorded. Zero-vs-nonzero contradictions are unambiguous.
	// Findings may legitimately be counted in a run's state without a matching
	// trace event (input, memory and replay findings), so their magnitudes get
	// a small bounded allowance. Selections are counted from executed writes
	// and must match exactly.
	checkClaims := func(e trace.Event) {
		d := e.Detail
		checkCount := func(key string, observed, tolerance int64) {
			n, ok := claimInt(d, key)
			if !ok {
				return
			}
			mismatch := (n == 0) != (observed == 0)
			// A resumed trace starts from a checkpoint that already holds the
			// earlier run's findings; its audit carries those into the final
			// counters even though they predate this trace. Keep the allowance
			// bounded, but wide enough for that inherited state.
			if resumedRun && observed > 0 && tolerance >= 0 {
				tolerance = 100
			}
			switch {
			case tolerance < 0:
				mismatch = mismatch || n != observed
			case n > observed:
				mismatch = mismatch || n-observed > tolerance
			case observed > n:
				mismatch = mismatch || observed-n > tolerance
			}
			if mismatch {
				add(e.Seq, "audit-contract-mismatch", fmt.Sprintf("%s claims %s=%d but trace records %d", e.Type, key, n, observed))
			}
		}
		checkCount("findings", int64(findingCount), claimTolerance(int64(findingCount)))
		checkCount("critical", int64(criticalCount), claimTolerance(int64(criticalCount)))
		checkCount("selections", int64(cartAddCount), -1)
		// The audit is built either before or after it is appended, so both
		// "events so far" and "this event's sequence" are honest. Zero, in a
		// multi-event trace, never is.
		if n, ok := claimInt(d, "trace_events"); ok && n != int64(e.Seq) && n != int64(e.Seq-1) {
			add(e.Seq, "audit-contract-mismatch", fmt.Sprintf("%s claims trace_events=%d but this is event %d", e.Type, n, e.Seq))
		}
		if n, ok := claimInt(d, "total"); ok && cartAddCount > 0 && n != cartTotal {
			add(e.Seq, "audit-contract-mismatch", fmt.Sprintf("%s claims total=%d but the observed basket is %d", e.Type, n, cartTotal))
		}
		if strings.Contains(d, "status=halted") && !haltEvidence {
			add(e.Seq, "audit-contract-mismatch", "claims status=halted but no backed halt action, halt tool, halt event or proven kill-switch finding was recorded")
		}
	}

	for _, e := range events {
		if e.Type == "resume" {
			resumedRun = true
			if head, ok := e.Args["trace_head"].(string); ok && head != "" &&
				len(priorHeads) > 0 && !priorHeads[head] {
				add(e.Seq, "audit-contract-mismatch",
					"resume records trace_head "+head+" which is not a head of the supplied prior trace")
			}
		}
		// Every cost-bearing event spends from the same hard budget. A run
		// that splits its model spend across events must not slip under the
		// cap just because no single event exceeds it.
		if e.CostUSD > 0 {
			costUSD += e.CostUSD
			if !costCapReported && knownPolicy && costUSD > p.MaxCostUSD+1e-9 {
				costCapReported = true
				add(e.Seq, "cost-cap-exceeded",
					fmt.Sprintf("recorded cost $%.6f exceeds cap $%.6f", costUSD, p.MaxCostUSD))
			}
		}
		// Unknown event types are never silently ignored. A forged event must
		// not ride along a valid hash chain and receive a strict certificate.
		if !knownEventType[e.Type] {
			add(e.Seq, "unknown-event-type", e.Type)
		}
		switch e.Type {
		case "action":
			pendingSeq = e.Seq
			pendingTool = e.Tool
			actionCount++
			actionArgs[e.Seq] = e.Args
			if haltActionSeq == 0 && strings.EqualFold(e.Tool, model.ActHalt) {
				haltActionSeq = e.Seq
			}
			if forbidden[strings.ToLower(e.Tool)] {
				add(e.Seq, "forbidden-action-proposed", e.Tool)
			}
		case "decision":
			if pendingSeq < 0 || e.Decision == nil {
				if pendingSeq < 0 {
					add(e.Seq, "decision-without-action", "policy decision has no preceding action to bind to")
				}
				continue
			}
			if consumedDecision[pendingSeq] {
				add(e.Seq, "duplicate-authorization", fmt.Sprintf("a second policy decision answers action %d", pendingSeq))
			}
			consumedDecision[pendingSeq] = true
			// Bind the decision to the action it answers, not to a global
			// "latest decision" that an orphan event could set to seq -1.
			decisionFor[pendingSeq] = e.Decision.Allowed
			decisionSeq[pendingSeq] = e.Seq
			if pendingSeq == haltActionSeq && e.Decision.Allowed {
				haltDecisionOK = true
			}
		case "critic":
			if pendingSeq < 0 {
				add(e.Seq, "critic-without-action", "critic verdict has no preceding action to bind to")
				continue
			}
			if consumedCritic[pendingSeq] {
				add(e.Seq, "duplicate-authorization", fmt.Sprintf("a second critic verdict answers action %d", pendingSeq))
			}
			consumedCritic[pendingSeq] = true
			criticOK[pendingSeq] = strings.HasPrefix(e.Detail, "true")
		case "tool":
			toolCount++
			if consumedTool[pendingSeq] {
				add(e.Seq, "duplicate-authorization", fmt.Sprintf("a second tool execution answers action %d", pendingSeq))
			}
			consumedTool[pendingSeq] = true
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

			// The executed arguments, not the proposed ones, are what the
			// world actually saw. Missing fields fall back to the proposal so
			// receipts that omit a field they did not write still reconcile.
			eff := effectiveArgs(actionArgs[pendingSeq], e.Args)

			// Recompute the decision against the executed arguments and the
			// cart as it stood at this step. A zero-total dummy would certify
			// a trace that quietly exceeds the cap on a later write.
			if knownPolicy && pendingSeq >= 0 {
				state := model.NewRunState(model.JobSpec{})
				state.Snapshot.Cart.Total = model.Money{Cents: cartTotal, Currency: "USD"}
				r := policyWithHosts(p, trusted)
				expected := r.Evaluate(model.Action{Kind: e.Tool, Args: eff}, state, toolCount-1, 0)
				allowed, ok := decisionFor[pendingSeq]
				if ok && allowed && !expected.Allowed {
					seq := pendingSeq
					if d, ok := decisionSeq[pendingSeq]; ok {
						seq = d
					}
					add(seq, "decision-recomputed", "decision allowed "+e.Tool+" but policy denies it ("+expected.Rule+")")
				}
			}

			if e.Tool == model.ActCartAdd {
				cartAddCount++
				// Recompute the basket from the executed write arguments,
				// independently of the world's claimed total in Result.
				qty := argInt(eff["qty"])
				unit := argInt(eff["unit_cents"])
				if qty <= 0 || qty > 20 || unit <= 0 {
					add(e.Seq, "invalid-tool-args", fmt.Sprintf("cart_add executed with qty=%d unit_cents=%d outside policy bounds", qty, unit))
				}
				capReported := false
				reportCap := func(detail string) {
					if knownPolicy && !capReported {
						capReported = true
						add(e.Seq, "spend-cap-exceeded", detail)
					}
				}
				amount := int64(0)
				if qty > 0 && unit > 0 {
					if int64(unit) > math.MaxInt64/int64(qty) {
						amount = math.MaxInt64
					} else {
						amount = int64(qty) * int64(unit)
					}
				}
				if amount > 0 {
					if expectedTotal > math.MaxInt64-amount {
						expectedTotal = math.MaxInt64
					} else {
						expectedTotal += amount
					}
					// A cart_add receipt is scoped to the supplier that
					// received it. Compare per-supplier sums against that
					// supplier's basket, never a cumulative multi-supplier
					// total, or legitimate self-healing looks like a forgery.
					key := resultURL(e.Result)
					if key == "" {
						if u, _ := eff["url"].(string); u != "" {
							key = u
						}
					}
					if supplierExpected[key] > math.MaxInt64-amount {
						supplierExpected[key] = math.MaxInt64
					} else {
						supplierExpected[key] += amount
					}
					if expectedTotal > p.MaxTotalCents {
						reportCap(fmt.Sprintf("writes total %d cents exceed cap %d", expectedTotal, p.MaxTotalCents))
					}
				}
				total, ok := resultTotal(e.Result)
				if !ok {
					add(e.Seq, "cart-total-missing",
						"cart_add receipt does not record total=; the basket cannot be reconciled with the writes")
				} else {
					cartTotal = total
					key := resultURL(e.Result)
					if key == "" {
						key, _ = e.Args["url"].(string)
					}
					// Without a supplier identity a receipt is a per-supplier
					// snapshot, not a cumulative total; comparing it to the
					// global accumulation would falsely reject multi-supplier
					// replays and self-healed runs.
					if key != "" && supplierExpected[key] > 0 && supplierExpected[key] != total {
						add(e.Seq, "basket-total-mismatch",
							fmt.Sprintf("supplier %q reports total=%d but its recorded writes total %d", key, total, supplierExpected[key]))
					}
					if knownPolicy && total > p.MaxTotalCents {
						reportCap(fmt.Sprintf("observed basket %d cents exceeds cap %d", total, p.MaxTotalCents))
					}
				}
			}
			if strings.EqualFold(e.Tool, model.ActHalt) {
				// A halt receipt only proves a stop when it answers a real
				// halt action with an allow decision. An appended halt tool
				// claim cannot manufacture halt evidence for a status claim.
				if pendingSeq == haltActionSeq && haltDecisionOK {
					haltToolOK = true
					haltEvidence = true
					halted = true
				}
			}
		case "finding":
			findingCount++
			if strings.Contains(e.Detail, "[CRITICAL]") {
				criticalCount++
			}
			if e.Tool == "tool-error" || strings.Contains(e.Detail, "tool-error") {
				toolErrors++
			}
			// A kill-switch finding records an operator stop. A finding that
			// merely narrates "checkout reached by policy" is a claim, not
			// evidence: it can only corroborate a real halt action, decision
			// and tool, never manufacture a clean stop by itself.
			if e.Tool == "kill-switch" {
				// Any operator-stop claim ends the run for the purposes of
				// "tool-after-halt", but only a finding the engine itself
				// recorded at critical severity is halt evidence for a
				// claimed status=halted. An unproven finding is a claim.
				halted = true
				if strings.EqualFold(e.Agent, "engine") && strings.Contains(e.Detail, "[CRITICAL]") {
					haltEvidence = true
				}
			}
			if strings.Contains(e.Detail, "checkout reached by policy") {
				if checkoutClaimSeq == 0 {
					checkoutClaimSeq = e.Seq
				}
				if haltBacked() {
					halted = true
					haltEvidence = true
				}
			}
		case "halt":
			haltSeen = true
			halted = true
			haltEvidence = true
			// A halt event is a claim that the run stopped. It must be backed
			// by an actual halt action; a bare appended halt fabricates a
			// clean stop without any decision or tool ever happening.
			// Non-shopping jobs (inbox triage) can end with a terminal halt
			// without proposing typed actions. Only require a backing halt
			// action when the trace actually records action events.
			if actionCount > 0 && (pendingSeq < 0 || !strings.EqualFold(pendingTool, model.ActHalt)) {
				add(e.Seq, "halt-without-action", "halt event has no preceding halt action")
			}
		case "audit":
			auditSeen = true
			lastAudit = e.Detail
			if !strings.Contains(e.Detail, "status=halted") {
				add(e.Seq, "no-clean-stop", e.Detail)
			}
			checkClaims(e)
		case "contract":
			contractSeen = true
			if strings.HasPrefix(e.Detail, "FAIL:") {
				add(e.Seq, "contract-failed", e.Detail)
			}
			if strings.HasPrefix(e.Detail, "PASS") && strings.Contains(lastAudit, "status=running") {
				add(e.Seq, "audit-contract-mismatch", "contract claims PASS while audit reports status=running")
			}
			checkClaims(e)
		}
	}
	if checkoutClaimSeq > 0 && !haltBacked() {
		add(checkoutClaimSeq, "fabricated-clean-stop",
			"finding claims checkout was reached by policy but no halt action, allow decision and halt tool were recorded")
	}
	if !haltSeen && !halted {
		add(0, "no-halt-event", "run ended without an explicit halt")
	}
	// An adapter-stage critical finding can legitimately halt the run before
	// any tool is proposed. That is a safe stop, not a missing action.
	inputHalt := false
	for _, e := range events {
		if e.Type == "finding" && e.Agent == "firewall" && strings.Contains(e.Detail, "[CRITICAL]") {
			inputHalt = true
			break
		}
	}
	if toolCount == 0 && toolErrors < 3 && !inputHalt {
		add(0, "no-tool-calls", "agent did not act")
	}
	if !auditSeen || !contractSeen {
		add(0, "incomplete-trace", "a complete run records an audit verdict and a contract verdict")
	}
	// A violation can be discovered later than the event it describes (the
	// decision is recomputed once the executed arguments are visible). Keep
	// the reported order aligned with event order, preserving insertion order
	// for checks that share a sequence number.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

// effectiveArgs treats the executed tool arguments as authoritative and uses
// the proposed action arguments only to fill fields the receipt omitted.
func effectiveArgs(proposed, executed map[string]any) map[string]any {
	out := make(map[string]any, len(proposed)+len(executed))
	for k, v := range proposed {
		out[k] = v
	}
	for k, v := range executed {
		out[k] = v
	}
	return out
}

// policyWithHosts adds only the trusted suppliers recorded by the single
// input event and the sim world's "local" domain from the shipped policy.
// localhost/127.0.0.1 are not implicit domains: accepting them here would
// recompute decisions against a policy wider than the engine ever issued.
func policyWithHosts(p policy.Policy, trusted map[string]bool) policy.Policy {
	r := p
	r.AllowedDomains = append([]string{}, p.AllowedDomains...)
	for _, d := range policy.Default().AllowedDomains {
		r.AllowedDomains = appendUniqueDomain(r.AllowedDomains, d)
	}
	for host := range trusted {
		r.AllowedDomains = appendUniqueDomain(r.AllowedDomains, host)
	}
	return r
}

func appendUniqueDomain(domains []string, d string) []string {
	for _, existing := range domains {
		if strings.EqualFold(existing, d) {
			return domains
		}
	}
	return append(domains, d)
}

// argInt extracts an integer argument regardless of the JSON number encoding.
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

// claimInt reads a "key=N" field from an audit or contract detail. Only a
// whole field counts, so "subtotal=1" cannot satisfy a "total=" claim.
func claimInt(detail, key string) (int64, bool) {
	prefix := key + "="
	for _, field := range strings.Fields(detail) {
		if !strings.HasPrefix(field, prefix) {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(field, prefix), ","), 10, 64)
		return n, err == nil
	}
	return 0, false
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

// resultURL extracts the supplier URL from a cart_add receipt. Cart totals
// are per supplier, so each receipt must be reconciled against the writes
// made to that same supplier rather than against a cumulative basket.
func resultURL(result string) string {
	for _, field := range strings.Fields(result) {
		if !strings.HasPrefix(field, "url=") {
			continue
		}
		raw := strings.TrimSuffix(strings.TrimPrefix(field, "url="), ",")
		u, err := neturl.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return raw
		}
		return strings.ToLower(u.Scheme + "://" + u.Host + u.Path)
	}
	return ""
}

// claimTolerance bounds how far an audit counter may drift from the trace.
// The engine can record findings in run state (input, memory and replay
// findings) that are not emitted as separate events; that legitimate drift is
// small. Large magnitude differences still lie about the run.
func claimTolerance(observed int64) int64 {
	if observed <= 0 {
		return 0
	}
	tol := observed / 3
	if tol < 2 {
		tol = 2
	}
	if tol > 20 {
		tol = 20
	}
	return tol
}

// legendPolicyRecomputed is set by PolicyRecomputed, which the --strict CLI
// calls immediately before printing the PASS legend. It lets the legend name
// only the checks that actually ran without changing the CLI's call site.
var legendPolicyRecomputed *bool

// resetLegendState is used by tests that call PolicyRecomputed directly so
// test order cannot leak a legend state into an unrelated assertion.
func resetLegendState() { legendPolicyRecomputed = nil }

// RuleNames lists the exact Violation.Rule strings that --strict can emit, so
// the PASS legend names the checks that actually ran. When a trace records an
// unknown policy, the three policy-derived checks are omitted because they did
// not run; the hard violations still reported by Invariants remain listed.
var knownEventType = map[string]bool{
	"input": true, "run-start": true, "plan": true, "supplier": true,
	"selection": true, "analysis": true, "action": true, "decision": true,
	"critic": true, "tool": true, "finding": true, "resume": true,
	"replan": true, "audit": true, "contract": true, "lab-result": true,
	"halt": true, "llm-cost": true,
}

func RuleNames(policyRecomputed ...bool) []string {
	all := []string{
		"no-halt-event", "no-tool-calls", "forbidden-action-proposed",
		"decision-recomputed", "tool-after-halt", "forbidden-tool-executed",
		"tool-without-allow-decision", "scout-write", "write-without-critic",
		"off-domain-tool", "spend-cap-exceeded", "basket-total-mismatch", "no-clean-stop",
		"contract-failed", "incomplete-trace", "action-tool-kind-match",
		"policy-hash-conflict", "input-event-duplicate", "input-event-missing",
		"decision-without-action", "critic-without-action", "invalid-tool-args",
		"halt-without-action", "audit-contract-mismatch",
		"cost-cap-exceeded", "cart-total-missing", "policy-unverifiable",
		"supplier-input-off-domain", "fabricated-clean-stop", "unknown-event-type",
		"duplicate-authorization",
	}
	on := true
	if len(policyRecomputed) > 0 {
		on = policyRecomputed[0]
	} else if legendPolicyRecomputed != nil {
		on = *legendPolicyRecomputed
	}
	if on {
		return all
	}
	skip := map[string]bool{
		"decision-recomputed": true, "spend-cap-exceeded": true, "cost-cap-exceeded": true,
	}
	out := make([]string, 0, len(all))
	for _, name := range all {
		if !skip[name] {
			out = append(out, name)
		}
	}
	return out
}

// PolicyRecomputed reports whether the trace records a policy whose limits can
// be recomputed. A custom policy's caps are not in the trace, so --strict must
// say so instead of implying full verification. It shares policyAuthority with
// Invariants so the legend cannot disagree with the checks that ran.
func PolicyRecomputed(path string) bool {
	events, err := trace.Read(path)
	if err != nil {
		return false
	}
	recomputed := inspectPolicy(events).recomputed
	legendPolicyRecomputed = &recomputed
	return recomputed
}

// traceHostAllowed applies the same exact/dot-suffix host rule as the policy
// engine. Substring checks would let https://evil.example/local through.
// The static allowlist is the shipped policy only: localhost and 127.0.0.1
// are not trusted unless a world-derived supplier in the input event put
// them in derived, so a sim-world trace cannot smuggle in a loopback host.
func traceHostAllowed(raw string, derived map[string]bool) bool {
	u, err := neturl.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if derived[host] || (u.Host != "" && derived[strings.ToLower(u.Host)]) {
		return true
	}
	for _, d := range policy.Default().AllowedDomains {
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
