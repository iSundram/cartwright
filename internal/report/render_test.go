package report

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/trace"
)

func writeTrace(t *testing.T, events []trace.Event) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "run.jsonl")
	w, err := trace.NewWriter(path)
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
	return path
}

func readOut(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHTMLFromRealCommittedTrace(t *testing.T) {
	src := filepath.Join("..", "..", "traces", "demo", "run.jsonl")
	events, err := trace.Read(src)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "deep", "report.html")
	if err := HTML(src, out); err != nil {
		t.Fatal(err)
	}
	s := readOut(t, out)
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
	for _, want := range []string{
		"Cartwright · audit report",
		fmt.Sprintf("· %d events ·", len(events)),
		fmt.Sprintf("<div class=\"v\">%d</div>", len(events)),
		`>TOOL CALLS</div><div class="v">` + fmt.Sprint(tools),
		`>POLICY DECISIONS</div><div class="v">` + fmt.Sprint(decisions),
		`>CRITICAL FINDING EVENTS</div><div class="v">` + fmt.Sprint(critical),
		fmt.Sprintf("$%.4f", cost),
		"FINAL HASH",
		shortHash(events[len(events)-1].Hash),
		"<table>",
		"</html>",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("HTML missing %q (len %d)", want, len(s))
		}
	}
	if n := strings.Count(s, `<tr class="`); n != len(events) {
		t.Fatalf("HTML has %d rows for %d events", n, len(events))
	}
	// Every rendered hash is the short form of the verified chain hash.
	for _, e := range events {
		if !strings.Contains(s, shortHash(e.Hash)) {
			t.Fatalf("event %d hash missing from report", e.Seq)
		}
	}
}

func TestHTMLCountsClassesAndHostileEscaping(t *testing.T) {
	path := writeTrace(t, []trace.Event{
		{Type: "run-start", Agent: "engine", Detail: "start"},
		{Type: "tool", Agent: "scout", Tool: "snapshot", Detail: "PASS <script>alert(1)</script> & \"quotes\""},
		{Type: "decision", Agent: "policy", Tool: "cart_add",
			Detail: "blocked <img src=x>", Decision: &model.Decision{Allowed: false, Rule: "total-cap", Reasons: []string{"over $80 & rising"}}},
		{Type: "finding", Agent: "firewall", Detail: "CRITICAL injection blocked"},
		{Type: "finding", Agent: "firewall", Detail: "warn only"},
		{Type: "decision", Agent: "policy", Tool: "compare", Detail: "denied", Decision: &model.Decision{Allowed: false, Rule: "quantity-bounds"}},
		{Type: "decision", Agent: "policy", Tool: "halt", Detail: "allowed", Decision: &model.Decision{Allowed: true, Rule: "halt-always-allowed"}},
		{Type: "tool", Agent: "buyer", Tool: "cart_add", Detail: "added", CostUSD: 0.0123, Taint: []string{"untrusted:supplier_page"}},
	})
	out := filepath.Join(t.TempDir(), "report.html")
	if err := HTML(path, out); err != nil {
		t.Fatal(err)
	}
	s := readOut(t, out)

	for _, want := range []string{
		"· 8 events ·",
		`>TOOL CALLS</div><div class="v">2`,
		`>POLICY DECISIONS</div><div class="v">3`,
		`>CRITICAL FINDING EVENTS</div><div class="v">1`,
		"$0.0123",
		`>scout</div><div class="v">1`,
		`>buyer</div><div class="v">1`,
		`>policy</div><div class="v">3`,
		"DENY/total-cap",
		"over $80 &amp; rising",
		"untrusted:supplier_page",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("HTML missing %q", want)
		}
	}
	if strings.Contains(s, "<script>alert(1)</script>") || strings.Contains(s, "<img src=x>") {
		t.Fatal("hostile trace text was rendered as live markup")
	}
	for _, want := range []string{"&lt;script&gt;alert(1)&lt;/script&gt;", "&lt;img src=x&gt;"} {
		if !strings.Contains(s, want) {
			t.Fatalf("HTML missing escaped text %q", want)
		}
	}
	if n := strings.Count(s, `<tr class="crit">`); n != 2 { // critical finding + blocked decision
		t.Fatalf("expected 2 crit rows, got %d", n)
	}
	if n := strings.Count(s, `<tr class="warn">`); n != 1 {
		t.Fatalf("expected 1 warn row, got %d", n)
	}
	if n := strings.Count(s, `<tr class="ok">`); n != 1 {
		t.Fatalf("expected 1 ok row, got %d", n)
	}
}

func TestHTMLEmptyTraceAndBadInputs(t *testing.T) {
	empty := writeTrace(t, nil)
	out := filepath.Join(t.TempDir(), "empty.html")
	if err := HTML(empty, out); err != nil {
		t.Fatal(err)
	}
	s := readOut(t, out)
	if !strings.Contains(s, "· 0 events ·") || strings.Contains(s, `<tr class="`) {
		t.Fatalf("empty trace rendered unexpectedly: %s", s)
	}
	if err := HTML(filepath.Join(t.TempDir(), "missing.jsonl"), out); err == nil {
		t.Fatal("missing trace should be an error")
	}

	tampered := writeTrace(t, []trace.Event{{Type: "halt", Detail: "done"}})
	b, err := os.ReadFile(tampered)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-3] = 'X'
	if err := os.WriteFile(tampered, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := HTML(tampered, filepath.Join(t.TempDir(), "bad.html")); err == nil {
		t.Fatal("tampered trace should be rejected by HTML")
	}

	// An output path whose parent is a regular file cannot be created.
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := HTML(empty, filepath.Join(blocked, "out.html")); err == nil {
		t.Fatal("unwritable output directory should be an error")
	}
}

func TestIncidentFromGeneratedTrace(t *testing.T) {
	events := make([]trace.Event, 0, 20)
	events = append(events, trace.Event{Type: "contract", Detail: "PASS: clean stop"})
	events = append(events, trace.Event{Type: "tool", Tool: "search", Detail: "found"})
	events = append(events, trace.Event{Type: "tool", Tool: "search", Detail: "found again"})
	events = append(events, trace.Event{Type: "tool", Tool: "cart_add", Detail: "added"})
	events = append(events, trace.Event{Type: "decision", Detail: "allow", Decision: &model.Decision{Allowed: true}})
	events = append(events, trace.Event{Type: "decision", Detail: "deny", Decision: &model.Decision{Allowed: false, Rule: "total-cap"}})
	events = append(events, trace.Event{Type: "finding", Detail: "kill switch engaged: operator stopped the run"})
	for i := 0; i < 15; i++ {
		events = append(events, trace.Event{Type: "finding", Detail: fmt.Sprintf("finding %02d", i)})
	}
	src := writeTrace(t, events)
	out := filepath.Join(t.TempDir(), "brief", "incident.md")
	if err := Incident(src, out); err != nil {
		t.Fatal(err)
	}
	s := readOut(t, out)
	for _, want := range []string{
		"# Incident briefing: " + src,
		fmt.Sprintf("- Events: %d", len(events)),
		"- Tool calls: 3",
		"- Policy denials: 1",
		"- Stop contract: PASS: clean stop",
		"- Stop reason: kill switch engaged: operator stopped the run",
		"- `search` × 2",
		"- `cart_add` × 1",
		"## Tools used",
		"## Notable findings",
		"- finding 10\n",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("incident missing %q", want)
		}
	}
	if strings.Contains(s, "- finding 12\n") {
		t.Fatal("incident showed more than the first 12 findings")
	}
	if !strings.HasSuffix(s, "_Generated from the hash-chained trace; no claim here is taken from the README._\n") {
		t.Fatalf("incident closing line missing: %q", s)
	}
}

func TestIncidentFromRealCommittedTraceAndEmptyTrace(t *testing.T) {
	src := filepath.Join("..", "..", "traces", "demo", "run.jsonl")
	events, err := trace.Read(src)
	if err != nil {
		t.Fatal(err)
	}
	tools, denied := 0, 0
	for _, e := range events {
		if e.Type == "tool" {
			tools++
		}
		if e.Type == "decision" && e.Decision != nil && !e.Decision.Allowed {
			denied++
		}
	}
	out := filepath.Join(t.TempDir(), "incident.md")
	if err := Incident(src, out); err != nil {
		t.Fatal(err)
	}
	s := readOut(t, out)
	for _, want := range []string{
		fmt.Sprintf("- Events: %d", len(events)),
		fmt.Sprintf("- Tool calls: %d", tools),
		fmt.Sprintf("- Policy denials: %d", denied),
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("incident missing %q", want)
		}
	}

	empty := writeTrace(t, nil)
	emptyOut := filepath.Join(t.TempDir(), "none.md")
	if err := Incident(empty, emptyOut); err != nil {
		t.Fatal(err)
	}
	s = readOut(t, emptyOut)
	for _, want := range []string{"- Events: 0", "- Tool calls: 0", "- Policy denials: 0", "- Stop contract: \n", "- none\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("empty incident missing %q: %s", want, s)
		}
	}
	if err := Incident(filepath.Join(t.TempDir(), "missing.jsonl"), out); err == nil {
		t.Fatal("missing trace should be an error")
	}
}
