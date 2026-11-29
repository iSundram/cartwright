package inputs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestHardLooseCentsRejectsNonFiniteStrings(t *testing.T) {
	// strconv.ParseFloat accepts Inf/NaN spellings; the json.Number path was
	// already guarded, the string path used to turn them into integer garbage.
	bad := []string{
		`"Inf"`, `"+Inf"`, `"-Inf"`, `"Infinity"`, `"-Infinity"`,
		`"NaN"`, `"inf"`, `"nan"`, `"1e400"`, `1e400`, `-1`, `"-1"`,
	}
	for _, raw := range bad {
		t.Run(raw, func(t *testing.T) {
			if v, err := looseCents(json.RawMessage(raw)); err == nil {
				t.Fatalf("looseCents(%s) = %d, want error", raw, v)
			}
		})
	}

	good := []struct {
		raw  string
		want int64
	}{
		{`"2.49"`, 249},
		{`"199"`, 199},
		{`" 1.05 "`, 105},
		{`2.49`, 249},
		{`199`, 199},
		{`"0"`, 0},
	}
	for _, c := range good {
		t.Run("valid "+c.raw, func(t *testing.T) {
			v, err := looseCents(json.RawMessage(c.raw))
			if err != nil || v != c.want {
				t.Fatalf("looseCents(%s) = (%d,%v), want (%d,nil)", c.raw, v, err, c.want)
			}
		})
	}
}

func TestHardLooseIntRejectsNonFiniteStrings(t *testing.T) {
	bad := []string{`"Inf"`, `"+Inf"`, `"-Inf"`, `"NaN"`, `"inf"`, `"1e400"`, `1e400`, `"2.5"`, `1.9`, `"abc"`}
	for _, raw := range bad {
		t.Run(raw, func(t *testing.T) {
			if v, err := looseInt(json.RawMessage(raw)); err == nil {
				t.Fatalf("looseInt(%s) = %d, want error", raw, v)
			}
		})
	}

	good := []struct {
		raw  string
		want int
	}{
		{`"2"`, 2},
		{`" 3 "`, 3},
		{`2`, 2},
		{`2.0`, 2},
		{`1e2`, 100},
	}
	for _, c := range good {
		t.Run("valid "+c.raw, func(t *testing.T) {
			v, err := looseInt(json.RawMessage(c.raw))
			if err != nil || v != c.want {
				t.Fatalf("looseInt(%s) = (%d,%v), want (%d,nil)", c.raw, v, err, c.want)
			}
		})
	}
}

func TestHardJSONTriggerRejectsNonFiniteNumbers(t *testing.T) {
	bad := []struct {
		name string
		body string
	}{
		{"item price Inf", `{"items":[{"id":"i1","name":"Oat","qty":1,"max_unit_cents":"Inf"}]}`},
		{"item price NaN", `{"items":[{"id":"i1","name":"Oat","qty":1,"max_unit_cents":"NaN"}]}`},
		{"item qty Inf", `{"items":[{"id":"i1","name":"Oat","qty":"Inf","max_unit_cents":199}]}`},
		{"item qty NaN", `{"items":[{"id":"i1","name":"Oat","qty":"NaN","max_unit_cents":199}]}`},
		{"max total Inf", `{"items":[{"id":"i1","name":"Oat","qty":1,"max_unit_cents":199}],"max_total":{"cents":"Inf","currency":"USD"}}`},
		{"max total NaN", `{"items":[{"id":"i1","name":"Oat","qty":1,"max_unit_cents":199}],"max_total":{"cents":"NaN","currency":"USD"}}`},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "trigger.json")
			if err := os.WriteFile(p, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := Parse(context.Background(), p,
				Options{MaxTotalCents: 8000, MaxUnitCents: 3000}); err == nil {
				t.Fatal("non-finite numeric string must be rejected by the trigger adapter")
			}
		})
	}

	t.Run("valid control", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "trigger.json")
		body := `{"items":[{"id":"i1","name":"Oat","qty":"2","max_unit_cents":"2.49"}],` +
			`"max_total":{"cents":"5000","currency":"USD"}}`
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		job, _, _, err := Parse(context.Background(), p,
			Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
		if err != nil {
			t.Fatal(err)
		}
		if len(job.Items) != 1 || job.Items[0].Qty != 2 || job.Items[0].MaxUnitCents != 249 {
			t.Fatalf("valid loose values were not normalised: %+v", job.Items)
		}
		if job.MaxTotal.Cents != 5000 {
			t.Fatalf("max total = %+v", job.MaxTotal)
		}
	})
}

func TestHardParseLinesQuantityBoundsConsistent(t *testing.T) {
	opt := Options{MaxTotalCents: 8000, MaxUnitCents: 3000}
	items, _ := parseLines(
		"Oat milk x20 @ 3.00\nBread x21 @ 2.00\nEggs x0 @ 1.00\n"+
			"Rice x99999999999999999999 @ 1.00\nCheese @ 1.50", opt)
	if len(items) != 2 {
		t.Fatalf("only quantities 1..20 should survive, got %+v", items)
	}
	if items[0].Name != "Oat milk" || items[0].Qty != 20 {
		t.Fatalf("boundary quantity 20 was rejected: %+v", items[0])
	}
	if items[1].Name != "Cheese" || items[1].Qty != 1 {
		t.Fatalf("default quantity was lost: %+v", items[1])
	}

	for _, qty := range []string{`0`, `-1`, `21`, `99999999999999999999`, `"Inf"`, `"NaN"`} {
		t.Run("json qty "+qty, func(t *testing.T) {
			body := `[{"id":"i","name":"X","qty":` + qty + `,"max_unit_cents":100}]`
			if got, err := looseItems(json.RawMessage(body)); err == nil {
				t.Fatalf("looseItems(%s) = %+v, want error", qty, got)
			}
		})
	}
	if got, err := looseItems(json.RawMessage(
		`[{"id":"i","name":"X","qty":20,"max_unit_cents":100}]`)); err != nil || len(got) != 1 {
		t.Fatalf("boundary quantity 20 should be accepted: %+v %v", got, err)
	}
}
