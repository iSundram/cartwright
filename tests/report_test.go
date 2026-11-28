package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/report"
)

func TestHTMLReportRendersTrace(t *testing.T) {
	src := "../traces/demo/run.jsonl"
	if _, err := os.Stat(src); err != nil {
		t.Skip("demo trace not present")
	}
	out := filepath.Join(t.TempDir(), "report.html")
	if err := report.HTML(src, out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"Cartwright · audit report", "POLICY DECISIONS", "<table>", "FINAL HASH"} {
		if !strings.Contains(s, want) {
			t.Fatalf("report missing %q", want)
		}
	}
	if strings.Count(s, "<tr class") < 100 {
		t.Fatalf("too few rows: %d", strings.Count(s, "<tr class"))
	}
}
