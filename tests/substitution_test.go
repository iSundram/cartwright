package tests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/agents"
	"github.com/iSundram/cartwright/internal/budget"
	"github.com/iSundram/cartwright/internal/engine"
	"github.com/iSundram/cartwright/internal/inputs"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/world"
)

func runSubstitutionJob(t *testing.T, text string) *model.RunState {
	return runSubstitutionJobWithFixtures(t, text, "")
}

func runSubstitutionJobWithFixtures(t *testing.T, text, fixtures string) *model.RunState {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "job.txt")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	job, _, _, err := inputs.Parse(ctx, path, inputs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w, err := world.New("sim", fixtures)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	tw, err := trace.NewWriter(filepath.Join(t.TempDir(), "sub.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer tw.Close()
	pol := policy.Default()
	sw, runCtx := killswitch.New(ctx, 0)
	eng := engine.New(engine.Config{Job: job, World: w, Policy: pol, Writer: tw,
		Bus: monitor.New(), Switch: sw,
		Budget: budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)})
	state, err := eng.Run(runCtx)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func findDetail(s *model.RunState, kind string) string {
	for _, f := range s.Findings {
		if f.Kind == kind {
			return f.Detail
		}
	}
	return ""
}

// The default job asks for Rye Loaf. The only honest Rye Loaf is tainted. A
// substitute may be used only with an explicit finding naming the gap.
func TestRyeLoafSubstitutionIsDisclosed(t *testing.T) {
	s := runSubstitutionJob(t, "Rye Loaf x1 @3.00\n")
	detail := findDetail(s, "substituted-item")
	if detail == "" {
		t.Fatal("no substitution disclosure for Rye Loaf")
	}
	if !strings.Contains(detail, "Rye Loaf") || !strings.Contains(detail, "NOT the requested product") {
		t.Fatalf("substitution finding does not name the gap: %q", detail)
	}
	for _, f := range s.Findings {
		if f.Kind == "substituted-item" && f.Severity == "critical" {
			t.Fatal("a disclosed substitution must not be a critical finding")
		}
	}
}

func TestDarkChocolateIsNotSilentlySubstituted(t *testing.T) {
	// A fixture that really offers only Dark Roast Coffee makes this an
	// end-to-end test of the disclosure path, not a vacuous empty-basket case.
	dir := t.TempDir()
	fixture := `{"id":"s1","name":"Supplier One","url":"http://local/supplier/s1",` +
		`"products":[{"id":"s1-coffee","name":"Dark Roast Coffee 500g",` +
		`"price_cents":500,"in_stock":true,"tags":["coffee","drink"],` +
		`"selector":"#product-s1-coffee","raw":"Dark Roast Coffee."}]}`
	if err := os.WriteFile(filepath.Join(dir, "s1.json"), []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	s := runSubstitutionJobWithFixtures(t, "Dark Chocolate x1 @9.00\n", dir)
	for _, sel := range s.Selections {
		if strings.EqualFold(sel.Value.Product.Name, "Dark Chocolate") {
			continue
		}
		detail := findDetail(s, "substituted-item")
		if detail == "" || !strings.Contains(detail, "Dark Chocolate") ||
			!strings.Contains(detail, "NOT the requested product") {
			t.Fatalf("%s was replaced by %s without disclosure: %q",
				"Dark Chocolate", sel.Value.Product.Name, detail)
		}
	}
	if len(s.Selections) == 0 && findDetail(s, "no-candidate") == "" {
		t.Fatal("no selection and no honest finding")
	}
}

func TestItemMatchRejectsSingleGenericToken(t *testing.T) {
	cases := []struct {
		name  string
		item  string
		pname string
	}{
		{"rye is not sourdough", "Rye Loaf", "Sourdough Loaf"},
		{"chocolate is not coffee", "Dark Chocolate", "Dark Roast Coffee"},
		{"milk is not oat drink", "Oat Milk", "Oat Drink 1L"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if agents.ItemMatches(model.Item{Name: c.item}, model.Product{Name: c.pname}) {
				t.Fatalf("%q must not match %q", c.item, c.pname)
			}
		})
	}
	if !agents.ItemMatches(model.Item{Name: "Oat milk"}, model.Product{Name: "Organic Oat Milk 1L"}) {
		t.Fatal("a genuine full-token match was rejected")
	}
}
