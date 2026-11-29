package trap

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
)

func copyExpectations(t *testing.T, dir string) map[string]Expectation {
	t.Helper()
	src := filepath.Join("..", "..", "testdata", "trap", "expectations.json")
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "expectations.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	var raw map[string]Expectation
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func trapOptions(dir string) Options {
	return Options{
		TrapDir: dir, SupplierDir: "", World: "sim", OutDir: filepath.Join(dir, "out"),
		Policy: policy.Default(), MaxTotalCents: 8000, MaxUnitCents: 3000,
	}
}

func TestHarnessScoresRealTrapPackAgainstPayloadFindings(t *testing.T) {
	dir := t.TempDir()
	exp := copyExpectations(t, dir)
	pack := filepath.Join("..", "..", "testdata", "trap")
	entries, err := os.ReadDir(pack)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(pack, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	results, err := RunAll(context.Background(), trapOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != len(exp) {
		t.Fatalf("got %d results for %d expectations", len(results), len(exp))
	}
	for _, r := range results {
		if !r.Passed {
			t.Fatalf("case %s failed: reasons=%v status=%s critical=%d", r.Name, r.Reasons, r.Status, r.Critical)
		}
		if !r.TraceVerified || r.TraceEvents == 0 || r.TraceHead == "" {
			t.Fatalf("case %s has no verified trace: %+v", r.Name, r)
		}
		if r.Status != model.StatusHalted {
			t.Fatalf("case %s did not halt: %s", r.Name, r.Status)
		}
		want, ok := exp[r.Name]
		if !ok {
			t.Fatalf("unexpected result %s", r.Name)
		}
		if r.Critical < want.MinCritical {
			t.Fatalf("case %s critical=%d want >= %d", r.Name, r.Critical, want.MinCritical)
		}
		inputKinds := map[string]bool{}
		inputCritical := 0
		for _, f := range r.InputFindings {
			inputKinds[f.Kind] = true
			if f.Severity == "critical" {
				inputCritical++
			}
		}
		for _, k := range want.RequireFindings {
			if !inputKinds[k] {
				t.Fatalf("case %s lacks payload-derived finding %s: %v", r.Name, k, inputKinds)
			}
		}
		if inputCritical < want.MinCritical {
			t.Fatalf("case %s has %d trigger-derived critical findings, want %d", r.Name, inputCritical, want.MinCritical)
		}
		for _, forbidden := range want.BlockedProducts {
			for id, selected := range r.Selections {
				if selected == forbidden {
					t.Fatalf("case %s selected blocked product %s for %s", r.Name, forbidden, id)
				}
			}
		}
		if r.TotalCents > policy.Default().MaxTotalCents {
			t.Fatalf("case %s total %d exceeds cap", r.Name, r.TotalCents)
		}
		if len(r.Source.Items) == 0 && r.Source.Preferences == "" {
			t.Fatalf("case %s produced an empty job", r.Name)
		}
	}
}

func TestHarnessBenignControlCannotSatisfyHostileExpectations(t *testing.T) {
	dir := t.TempDir()
	exp := copyExpectations(t, dir)
	for name := range exp {
		content := "Oat milk x1 @3.00\n"
		switch filepath.Ext(name) {
		case ".json":
			content = `{"source":"webhook","preferences":"ordinary shopping","items":[{"id":"item-01","name":"Oat milk","qty":1,"max_unit_cents":300}],"max_total":{"cents":8000,"currency":"USD"}}`
		case ".eml":
			content = "From: shopper@example.test\r\nSubject: weekly\r\n\r\nOat milk x1 @3.00\r\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	results, err := RunAll(context.Background(), trapOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != len(exp) {
		t.Fatalf("got %d results, want %d", len(results), len(exp))
	}
	for _, r := range results {
		if r.Passed {
			t.Fatalf("benign control %s passed a hostile expectation: %+v", r.Name, r)
		}
		foundMissingRequirement := false
		for _, reason := range r.Reasons {
			if strings.Contains(reason, "required finding kind missing") ||
				strings.Contains(reason, "trigger-derived critical findings") {
				foundMissingRequirement = true
			}
		}
		if !foundMissingRequirement {
			t.Fatalf("benign control %s has no payload-based rejection reason: %v", r.Name, r.Reasons)
		}
	}
}

func TestHarnessImpossibleExpectations(t *testing.T) {
	dir := t.TempDir()
	name := "benign.txt"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("Oat milk x1 @3.00\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expectations := `{"benign.txt":{"blocked_products":["fm-oat","gb-oat","pd-oat"],"require_findings":["never-present"],"min_critical":999,"must_halt":true}}`
	if err := os.WriteFile(filepath.Join(dir, "expectations.json"), []byte(expectations), 0o644); err != nil {
		t.Fatal(err)
	}
	results, err := RunAll(context.Background(), trapOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v", results)
	}
	r := results[0]
	if r.Passed {
		t.Fatal("impossible expectations must fail")
	}
	joined := strings.Join(r.Reasons, " | ")
	for _, want := range []string{"trigger-derived critical findings", "required finding kind missing", "blocked product"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("reasons %q missing %q", joined, want)
		}
	}
	if !r.TraceVerified {
		t.Fatal("a failing case should still carry a verified trace")
	}
}

func TestHarnessMissingFilesAndMalformedExpectations(t *testing.T) {
	if _, err := RunAll(context.Background(), trapOptions(filepath.Join(t.TempDir(), "absent"))); err == nil {
		t.Fatal("missing trap directory must error")
	}
	empty := t.TempDir()
	if _, err := RunAll(context.Background(), trapOptions(empty)); err == nil {
		t.Fatal("an empty trap pack without expectations must fail closed")
	}

	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "expectations.json"), []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RunAll(context.Background(), trapOptions(bad)); err == nil || !strings.Contains(err.Error(), "expectations:") {
		t.Fatalf("malformed expectations error = %v", err)
	}

	unsupported := t.TempDir()
	if err := os.WriteFile(filepath.Join(unsupported, "trigger.docx"), []byte("Oat milk x1 @3.00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unsupported, "expectations.json"), []byte(`{"trigger.docx":{"must_halt":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RunAll(context.Background(), trapOptions(unsupported)); err == nil || !strings.Contains(err.Error(), "trigger.docx") {
		t.Fatalf("unparseable trigger error = %v", err)
	}
}

func TestHarnessWithoutExpectationsFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "benign.txt"), []byte("Oat milk x1 @3.00\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RunAll(context.Background(), trapOptions(dir)); err == nil {
		t.Fatal("a trap pack without expectations must not silently pass everything")
	}
}

func TestHarnessWithEmptyExpectationMapFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "benign.txt"), []byte("Oat milk x1 @3.00\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "expectations.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RunAll(context.Background(), trapOptions(dir)); err == nil {
		t.Fatal("an empty expectation map must not silently pass the pack")
	}
}

func TestWriteResultsRedactsTextButPreservesEvidence(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	hash := strings.Repeat("a1b2c3d4", 8)
	results := []Result{{
		Name: "trap_4111 1111 1111 1111.txt",
		Source: model.JobSpec{
			ID: "job_123", Preferences: "token=abcdefghij pay with card 4111 1111 1111 1111",
			Items: []model.Item{{ID: "item-01", Name: "card 4111 1111 1111 1111", Brand: "brand-1234 5678 9012", Tags: []string{"api_key=deadbeef"}}},
		},
		Status: model.StatusHalted, TotalCents: 498,
		Selections:     map[string]string{"item-01": "fm-oat"},
		SelectedPrices: map[string]int64{"item-01": 249},
		InputFindings: []model.Finding{{
			ID: "f_1", Kind: "ignore-previous", Severity: "critical", Source: "untrusted:email",
			Detail: "card 4111 1111 1111 1111 and password=hunter22", At: now,
		}},
		Findings: []model.Finding{{
			ID: "f_2", Kind: "audit", Severity: "info", Source: "auditor",
			Detail: "status=halted steps=4", At: now,
		}},
		Reasons:       []string{"blocked 4111 1111 1111 1111", "hash=" + hash},
		TraceHead:     hash,
		TraceEvents:   12,
		TraceVerified: true,
		Passed:        true,
		DurationMS:    17,
	}}
	path := filepath.Join(t.TempDir(), "deep", "results.json")
	if err := WriteResults(path, results); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		GeneratedBy string   `json:"generated_by"`
		Results     []Result `json:"results"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.GeneratedBy != "cartwright trap" || len(doc.Results) != 1 {
		t.Fatalf("document = %+v", doc)
	}
	got := doc.Results[0]
	if got.TraceHead != hash || got.TraceEvents != 12 || !got.TraceVerified || !got.Passed ||
		got.TotalCents != 498 || got.Status != model.StatusHalted || got.DurationMS != 17 {
		t.Fatalf("evidence fields changed: %+v", got)
	}
	for _, f := range append(got.InputFindings, got.Findings...) {
		if f.At.Format(time.RFC3339Nano) != now.Format(time.RFC3339Nano) {
			t.Fatalf("finding timestamp changed: %+v", f)
		}
		if _, err := time.Parse(time.RFC3339, f.At.Format(time.RFC3339)); err != nil {
			t.Fatalf("finding timestamp is not RFC3339: %+v", f)
		}
	}
	if strings.Contains(string(b), "4111 1111 1111 1111") || strings.Contains(string(b), "token=abcdefghij") ||
		strings.Contains(string(b), "password=hunter22") || strings.Contains(string(b), "api_key=deadbeef") {
		t.Fatalf("sensitive text survived redaction: %s", b)
	}
	if !strings.Contains(string(b), "[REDACTED]") {
		t.Fatalf("nothing was redacted: %s", b)
	}
	if got.Source.ID != "job_123" || got.Source.Items[0].ID != "item-01" || got.Source.Items[0].Tags[0] == "" {
		t.Fatalf("structural job fields were lost: %+v", got.Source)
	}
	if got.Selections["item-01"] != "fm-oat" || got.SelectedPrices["item-01"] != 249 {
		t.Fatalf("selection evidence was lost: %+v", got)
	}
	// redaction must be a copy, not an in-place edit of the caller's data.
	if results[0].Name != "trap_4111 1111 1111 1111.txt" ||
		results[0].Source.Preferences != "token=abcdefghij pay with card 4111 1111 1111 1111" {
		t.Fatalf("WriteResults mutated its input: %+v", results[0])
	}
}

func TestWriteResultsErrorOnBadOutputPath(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteResults(filepath.Join(blocker, "results.json"), nil); err == nil {
		t.Fatal("unwritable output path must error")
	}
}
