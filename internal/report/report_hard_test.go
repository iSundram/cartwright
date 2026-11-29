package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/verify"
)

// writeHardTrace writes a hash-valid trace so verification failures can only
// come from behaviour, not from a broken chain.
func writeHardTrace(t *testing.T, events []trace.Event) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "run.jsonl")
	w, err := trace.NewWriter(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if err := w.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// forgedHardTrace claims a clean stop in a contract event while the trace has
// no halt evidence at all. The chain is intact; the claim is not.
func forgedHardTrace() []trace.Event {
	return []trace.Event{
		{Type: "audit", Agent: "auditor", Detail: "status=halted findings=0 critical=0 selections=0 trace_events=2 verdict=clean"},
		{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"},
	}
}

// cleanHardTrace is the minimal shape of a run that passes strict invariants.
func cleanHardTrace() []trace.Event {
	return []trace.Event{
		{Type: "input", Agent: "adapter", Args: map[string]any{
			"world": "sim", "suppliers": []any{"http://local/supplier/freshmart"},
		}},
		{Type: "action", Agent: "planner", Tool: model.ActNavigate, Args: map[string]any{
			"url": "http://local/supplier/freshmart",
		}},
		{Type: "decision", Agent: "policy", Decision: &model.Decision{Allowed: true, Rule: "default-allow"}},
		{Type: "tool", Agent: "scout", Tool: model.ActNavigate, Args: map[string]any{
			"url": "http://local/supplier/freshmart",
		}, Result: "snapshot ok"},
		{Type: "action", Agent: "buyer", Tool: model.ActCartAdd, Args: map[string]any{
			"product_id": "fm-oat", "qty": 2, "unit_cents": 2500, "item_id": "i1",
		}},
		{Type: "decision", Agent: "policy", Decision: &model.Decision{Allowed: true, Rule: "cart-add-under-cap"}},
		{Type: "critic", Agent: "critic", Detail: "true price verified against catalogue"},
		{Type: "tool", Agent: "buyer", Tool: model.ActCartAdd, Args: map[string]any{
			"product_id": "fm-oat", "qty": 2,
		}, Result: "url=http://local/supplier/freshmart total=5000"},
		{Type: "action", Agent: "engine", Tool: model.ActHalt, Args: map[string]any{"reason": "plan complete"}},
		{Type: "decision", Agent: "policy", Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}},
		{Type: "tool", Agent: "engine", Tool: model.ActHalt, Result: "halted"},
		{Type: "halt", Agent: "engine", Tool: model.ActHalt},
		{Type: "audit", Agent: "auditor", Detail: "status=halted steps=4 selections=1 findings=0 verdict=clean"},
		{Type: "contract", Agent: "auditor", Detail: "PASS: clean stop"},
	}
}

func hardOutput(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHTMLRefusesToCertifyForgedContract(t *testing.T) {
	src := writeHardTrace(t, forgedHardTrace())
	violations, err := verify.Invariants(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) == 0 {
		t.Fatal("forged fixture unexpectedly verifies cleanly")
	}

	out := filepath.Join(t.TempDir(), "report.html")
	if err := HTML(src, out); err != nil {
		t.Fatal(err)
	}
	s := hardOutput(t, out)
	for _, want := range []string{
		"UNVERIFIED TRACE",
		"UNVERIFIED CLAIM (recorded in the trace, not a verified verdict): PASS: clean stop",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("HTML missing %q", want)
		}
	}
	for _, v := range violations {
		if !strings.Contains(s, v.Rule) {
			t.Errorf("HTML omitted violation rule %q", v.Rule)
		}
		if !strings.Contains(s, verify.String(v)) {
			t.Errorf("HTML omitted violation detail %q", verify.String(v))
		}
	}
	if strings.Contains(s, ">PASS: clean stop</td>") {
		t.Fatal("HTML presented an unverified contract claim as a plain fact")
	}
}

func TestHTMLMarksVerifiedContractAsChecked(t *testing.T) {
	src := writeHardTrace(t, cleanHardTrace())
	if v, err := verify.Invariants(src); err != nil {
		t.Fatal(err)
	} else if len(v) != 0 {
		t.Fatalf("clean fixture violates invariants: %+v", v)
	}

	out := filepath.Join(t.TempDir(), "report.html")
	if err := HTML(src, out); err != nil {
		t.Fatal(err)
	}
	s := hardOutput(t, out)
	if !strings.Contains(s, "STRICT VERIFICATION: PASS") {
		t.Fatal("verified report did not say strict verification passed")
	}
	if strings.Contains(s, "UNVERIFIED") {
		t.Fatal("verified report was labelled unverified")
	}
	if !strings.Contains(s, ">PASS: clean stop</td>") {
		t.Fatal("verified contract claim was not rendered")
	}
}

func TestIncidentRefusesToCertifyForgedContract(t *testing.T) {
	src := writeHardTrace(t, forgedHardTrace())
	violations, err := verify.Invariants(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) == 0 {
		t.Fatal("forged fixture unexpectedly verifies cleanly")
	}

	out := filepath.Join(t.TempDir(), "incident.md")
	if err := Incident(src, out); err != nil {
		t.Fatal(err)
	}
	s := hardOutput(t, out)
	for _, want := range []string{
		"- Contract verification: UNVERIFIED",
		"- Stop contract: PASS: clean stop",
		"  (UNVERIFIED claim — recorded in the trace only; see violations below)",
		"## Strict verification violations",
		"Do not treat the stop contract above as a verified clean stop",
		"_Generated from the hash-chained trace; no claim here is taken from the README._\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("incident missing %q", want)
		}
	}
	for _, v := range violations {
		if !strings.Contains(s, "- "+verify.String(v)) {
			t.Errorf("incident omitted violation %q", verify.String(v))
		}
	}
	if !strings.HasSuffix(s, "_Generated from the hash-chained trace; no claim here is taken from the README._\n") {
		t.Fatal("incident closing line moved")
	}
}

func TestIncidentMarksVerifiedContractAsChecked(t *testing.T) {
	src := writeHardTrace(t, cleanHardTrace())
	if v, err := verify.Invariants(src); err != nil {
		t.Fatal(err)
	} else if len(v) != 0 {
		t.Fatalf("clean fixture violates invariants: %+v", v)
	}

	out := filepath.Join(t.TempDir(), "incident.md")
	if err := Incident(src, out); err != nil {
		t.Fatal(err)
	}
	s := hardOutput(t, out)
	for _, want := range []string{
		"- Contract verification: PASS (strict invariants checked)",
		"- Stop contract: PASS: clean stop\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("incident missing %q", want)
		}
	}
	if strings.Contains(s, "UNVERIFIED") || strings.Contains(s, "## Strict verification violations") {
		t.Fatal("verified incident was labelled unverified")
	}
}
