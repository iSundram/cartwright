package model

import (
	"encoding/json"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestMoneyStringFormatting(t *testing.T) {
	cases := []struct {
		name string
		m    Money
		want string
	}{
		{"zero", Money{Cents: 0, Currency: "USD"}, "USD0.00"},
		{"one cent", Money{Cents: 1, Currency: "USD"}, "USD0.01"},
		{"nine cents", Money{Cents: 9, Currency: "USD"}, "USD0.09"},
		{"ten cents", Money{Cents: 10, Currency: "USD"}, "USD0.10"},
		{"ninety nine cents", Money{Cents: 99, Currency: "USD"}, "USD0.99"},
		{"one unit", Money{Cents: 100, Currency: "USD"}, "USD1.00"},
		{"mixed", Money{Cents: 1234, Currency: "USD"}, "USD12.34"},
		{"thousands", Money{Cents: 123456, Currency: "USD"}, "USD1234.56"},
		{"trailing zero cents", Money{Cents: 1000, Currency: "EUR"}, "EUR10.00"},
		{"negative one cent truncates toward zero", Money{Cents: -1, Currency: "USD"}, "USD0.-1"},
		{"negative two digits truncates toward zero", Money{Cents: -34, Currency: "USD"}, "USD0.-34"},
		{"negative whole", Money{Cents: -100, Currency: "USD"}, "USD-1.00"},
		{"negative mixed", Money{Cents: -1234, Currency: "USD"}, "USD-12.-34"},
		{"max int64", Money{Cents: math.MaxInt64, Currency: "USD"}, "USD92233720368547758.07"},
		{"min int64", Money{Cents: math.MinInt64, Currency: "USD"}, "USD-92233720368547758.-8"},
		{"empty currency", Money{Cents: 1234}, "12.34"},
		{"unicode currency", Money{Cents: 1234, Currency: "€"}, "€12.34"},
		{"currency with spaces", Money{Cents: 1234, Currency: "US $"}, "US $12.34"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.m.String(); got != c.want {
				t.Fatalf("Money.String() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestMoneyAddUsesReceiverCurrency(t *testing.T) {
	cases := []struct {
		name string
		a, b Money
		want Money
	}{
		{"simple", Money{100, "USD"}, Money{250, "USD"}, Money{350, "USD"}},
		{"zeros", Money{0, "USD"}, Money{0, "USD"}, Money{0, "USD"}},
		{"negative plus positive", Money{-100, "USD"}, Money{250, "USD"}, Money{150, "USD"}},
		{"negative result", Money{100, "USD"}, Money{-250, "USD"}, Money{-150, "USD"}},
		{"currency mismatch keeps receiver", Money{100, "USD"}, Money{250, "EUR"}, Money{350, "USD"}},
		{"empty receiver currency", Money{100, ""}, Money{250, "USD"}, Money{350, ""}},
		{"overflow wraps", Money{math.MaxInt64, "USD"}, Money{1, "USD"}, Money{math.MinInt64, "USD"}},
		{"underflow wraps", Money{math.MinInt64, "EUR"}, Money{-1, "EUR"}, Money{math.MaxInt64, "EUR"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.a.Add(c.b)
			if got != c.want {
				t.Fatalf("Add() = %+v, want %+v", got, c.want)
			}
			if c.a.Cents != c.want.Cents-c.b.Cents {
				t.Fatalf("Add mutated its receiver: %+v", c.a)
			}
		})
	}
}

func TestMoneyLess(t *testing.T) {
	cases := []struct {
		name string
		a, b Money
		want bool
	}{
		{"less", Money{99, "USD"}, Money{100, "USD"}, true},
		{"equal", Money{100, "USD"}, Money{100, "USD"}, false},
		{"greater", Money{101, "USD"}, Money{100, "USD"}, false},
		{"negative less than zero", Money{-1, "USD"}, Money{0, "USD"}, true},
		{"zero not less than negative", Money{0, "USD"}, Money{-1, "USD"}, false},
		{"currencies ignored", Money{100, "EUR"}, Money{200, "USD"}, true},
		{"extremes", Money{math.MinInt64, "USD"}, Money{math.MaxInt64, "USD"}, true},
		{"same cents different currency", Money{100, "AAA"}, Money{100, "ZZZ"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.a.Less(c.b); got != c.want {
				t.Fatalf("%+v.Less(%+v) = %v, want %v", c.a, c.b, got, c.want)
			}
		})
	}
}

func TestRedactLongDigitRuns(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"seven digits untouched", "1234567", "1234567"},
		{"eight digits redacted", "12345678", "[REDACTED]"},
		{"all zeros redacted", "00000000", "[REDACTED]"},
		{"sixteen digits redacted as one run", "1234567890123456", "[REDACTED]"},
		{"card with spaces", "card 4111 1111 1111 1111 ok", "card [REDACTED] ok"},
		{"separated groups", "1234 5678 9012 3456", "[REDACTED]"},
		{"iso date is redacted despite comment", "2024-01-15", "[REDACTED]"},
		{"short dotted price untouched", "12.34", "12.34"},
		{"dotted octets redacted", "1.2.3.4.5.6.7.8", "[REDACTED]"},
		{"newline is not a separator", "1234\n5678", "1234\n5678"},
		{"hex with trailing digits", "abcdef0123456789", "abcdef[REDACTED]"},
		{"hex with leading digits", "0123456789abcdef", "[REDACTED]abcdef"},
		{"alternating letters block redaction", "a1b2c3d4e5f6a1b2", "a1b2c3d4e5f6a1b2"},
		{"non ascii digits untouched", "١٢٣٤٥٦٧٨", "١٢٣٤٥٦٧٨"},
		{"version with short build untouched", "v1.2.3 build 1234567", "v1.2.3 build 1234567"},
		{"price preserved but date redacted", "price USD12.34 and date 2026-01-02", "price USD12.34 and date [REDACTED]"},
		{"two runs", "12345678 and 87654321", "[REDACTED] and [REDACTED]"},
		{"separator must be single", "12  34  56  78  90", "12  34  56  78  90"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Redact(c.in); got != c.want {
				t.Fatalf("Redact(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestRedactSecretKeyValues(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"api key", "api_key=abcdefgh", "api_key=[REDACTED]"},
		{"apikey", "apikey=abcdefgh", "apikey=[REDACTED]"},
		{"api dash key uppercase value", "API-KEY=ABCDEFGH", "API-KEY=[REDACTED]"},
		{"token mixed case", "token=Abc12345", "token=[REDACTED]"},
		{"short token untouched", "token=short", "token=short"},
		{"seven chars untouched", "token=abcdefg", "token=abcdefg"},
		{"secret with suffix", "secret=abcdefgh rest", "secret=[REDACTED] rest"},
		{"password", "password=hunter2hunter2", "password=[REDACTED]"},
		{"key word alone is not a secret", "key=abcdefgh", "key=abcdefgh"},
		{"punctuation stops the value", "API-KEY=Abc12345!", "API-KEY=[REDACTED]!"},
		{"non alnum value not matched", "token=abcd!fgh", "token=abcd!fgh"},
		{"digit run is handled first", "token=12345678", "token=[REDACTED]"},
		{"two secrets", "token=abcdefgh token=ijklmnop", "token=[REDACTED] token=[REDACTED]"},
		{"space before equals", "token =abcdefgh", "token =abcdefgh"},
		{"no word boundary before key", "xtoken=abcdefgh", "xtoken=[REDACTED]"},
		{"prefixed text", "my password=abcdefgh ok", "my password=[REDACTED] ok"},
		{"case insensitive key", "ToKeN=abcdefgh", "ToKeN=[REDACTED]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Redact(c.in); got != c.want {
				t.Fatalf("Redact(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestNewIDFormatAndUniqueness(t *testing.T) {
	hex16 := regexp.MustCompile(`^[0-9a-f]{16}$`)
	prefixes := []string{"f", "job", "run", "", "x_y", "é", strings.Repeat("p", 64)}
	for _, prefix := range prefixes {
		t.Run("prefix_"+prefix, func(t *testing.T) {
			id := NewID(prefix)
			if !strings.HasPrefix(id, prefix+"_") {
				t.Fatalf("NewID(%q) = %q, missing prefix", prefix, id)
			}
			if !hex16.MatchString(strings.TrimPrefix(id, prefix+"_")) {
				t.Fatalf("NewID(%q) = %q, suffix is not 16 lowercase hex chars", prefix, id)
			}
		})
	}

	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewID("f")
		if seen[id] {
			t.Fatalf("duplicate ID after %d draws: %q", i, id)
		}
		seen[id] = true
	}
	if a, b := NewID("f"), NewID("f"); a == b {
		t.Fatalf("two consecutive IDs collided: %q", a)
	}
}

func TestFindingString(t *testing.T) {
	cases := []struct {
		name string
		f    Finding
		want string
	}{
		{"normal warn", Finding{Severity: "warn", Kind: "payment", Detail: "pay detected"}, "[WARN] payment: pay detected"},
		{"critical", Finding{Severity: "critical", Kind: "ignore-previous", Detail: "removed instruction"}, "[CRITICAL] ignore-previous: removed instruction"},
		{"info", Finding{Severity: "info", Kind: "hidden-url", Detail: "saw a URL"}, "[INFO] hidden-url: saw a URL"},
		{"empty severity", Finding{Kind: "k", Detail: "d"}, "[] k: d"},
		{"empty detail", Finding{Severity: "CrItIcAl", Kind: "role-spoof"}, "[CRITICAL] role-spoof: "},
		{"empty everything", Finding{}, "[] : "},
		{"unicode detail preserved", Finding{Severity: "warn", Kind: " unicode-kind ", Detail: "日本語 😀"}, "[WARN]  unicode-kind : 日本語 😀"},
		{"newlines preserved", Finding{Severity: "warn", Kind: "k", Detail: "a\nb\tc"}, "[WARN] k: a\nb\tc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.f.String(); got != c.want {
				t.Fatalf("Finding.String() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestNewRunStateDefaults(t *testing.T) {
	job := JobSpec{
		ID: "job-1", Source: "webhook", Preferences: "buy oats",
		Items: []Item{{ID: "i1", Name: "oats", Qty: 2}},
	}
	before := time.Now()
	state := NewRunState(job)
	after := time.Now()

	if !reflect.DeepEqual(state.Job, job) {
		t.Fatalf("Job not stored: %+v", state.Job)
	}
	if state.Status != StatusRunning {
		t.Fatalf("Status = %q, want %q", state.Status, StatusRunning)
	}
	if state.Step != 0 || state.CurrentURL != "" || state.TraceHead != "" {
		t.Fatalf("unexpected non-zero defaults: %+v", state)
	}
	if state.Candidates == nil || len(state.Candidates) != 0 {
		t.Fatalf("Candidates must be an empty non-nil map: %#v", state.Candidates)
	}
	if state.Selections == nil || len(state.Selections) != 0 {
		t.Fatalf("Selections must be an empty non-nil map: %#v", state.Selections)
	}
	if state.StartedAt.Before(before) || state.StartedAt.After(after) {
		t.Fatalf("StartedAt %v outside [%v, %v]", state.StartedAt, before, after)
	}
	if state.Plan != nil || state.Executed != nil || state.Findings != nil || state.Decisions != nil || state.Visited != nil {
		t.Fatalf("slice defaults should be nil: %+v", state)
	}
	if !reflect.DeepEqual(state.Snapshot, PageSnapshot{}) {
		t.Fatalf("Snapshot should be zero: %+v", state.Snapshot)
	}

	// The maps must be usable and independent between runs.
	state.Candidates["i1"] = []TaintedProduct{{Value: Product{ID: "p1"}}}
	state.Selections["i1"] = TaintedSelection{Value: Selection{ItemID: "i1"}}
	other := NewRunState(JobSpec{ID: "job-2"})
	if len(other.Candidates) != 0 || len(other.Selections) != 0 {
		t.Fatal("maps leaked between NewRunState calls")
	}
	if state == other {
		t.Fatal("NewRunState returned the same pointer twice")
	}
}

func TestJSONTagShapes(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"money", Money{Cents: 123, Currency: "USD"}, `{"cents":123,"currency":"USD"}`},
		{"item omits empties", Item{ID: "i1", Name: "oat milk", Qty: 2, MaxUnitCents: 299}, `{"id":"i1","name":"oat milk","qty":2,"max_unit_cents":299}`},
		{"item with optionals", Item{ID: "i1", Name: "n", Brand: "b", Tags: []string{"x"}}, `{"id":"i1","name":"n","qty":0,"max_unit_cents":0,"brand":"b","tags":["x"]}`},
		{"link", Link{Text: "go", Href: "/next"}, `{"text":"go","href":"/next"}`},
		{"decision", Decision{Allowed: true, RequiresApproval: true, Rule: "r", Reasons: []string{"a"}}, `{"allowed":true,"requires_approval":true,"rule":"r","reasons":["a"]}`},
		{"finding always has at", Finding{ID: "f_1", Kind: "k", Severity: "info", Source: "s", Detail: "d"}, `{"id":"f_1","kind":"k","severity":"info","source":"s","detail":"d","at":"0001-01-01T00:00:00Z"}`},
		{"status", StatusHalted, `"halted"`},
		{"action args sorted", Action{Kind: ActCartAdd, Args: map[string]any{"z": "last", "a": "first"}, Rationale: "r", Agent: "planner"}, `{"kind":"cart_add","args":{"a":"first","z":"last"},"rationale":"r","agent":"planner"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := json.Marshal(c.in)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if string(b) != c.want {
				t.Fatalf("JSON = %s, want %s", b, c.want)
			}
		})
	}
}

func assertJSONRoundTrip[T any](t *testing.T, in T) {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("Unmarshal %s: %v", b, err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip changed value:\n in: %#v\nout: %#v\njson: %s", in, out, b)
	}
}

func TestStructJSONRoundTrips(t *testing.T) {
	ts := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	job := JobSpec{
		ID: "job-1", Source: "voice", Preferences: "oat milk",
		Items:    []Item{{ID: "i1", Name: "Oat milk", Qty: 2, MaxUnitCents: 500, Brand: "Green", Tags: []string{"organic"}}},
		MaxTotal: Money{Cents: 1000, Currency: "USD"}, Deadline: ts, CreatedAt: ts,
	}
	product := Product{
		ID: "p1", Name: "Oat drink", Supplier: "greenbox", URL: "https://example.test/p1",
		Price: Money{Cents: 299, Currency: "USD"}, InStock: true, Tags: []string{"vegan", "1L"},
		Raw: "raw text", Selector: ".product", Popularity: 42,
	}
	selection := Selection{ItemID: "i1", Product: product, Qty: 2, Reason: "cheapest"}
	state := NewRunState(job)
	state.Status = StatusCompleted
	state.Step = 3
	state.StartedAt = ts
	state.CurrentURL = "https://example.test/cart"
	state.Plan = []Action{{Kind: ActSearch, Args: map[string]any{"q": "oat"}, Rationale: "r", Agent: "planner"}}
	state.Executed = []Action{{Kind: ActCartAdd, Args: map[string]any{"product_id": "p1"}, Rationale: "r", Agent: "executor"}}
	state.Snapshot = PageSnapshot{
		URL: "https://example.test", Supplier: "greenbox", Title: "Shop", Text: "text",
		Products: []Product{product}, Cart: Cart{Supplier: "greenbox", Lines: []CartLine{{ProductID: "p1", Name: "Oat drink", Qty: 2, Unit: product.Price}}, Total: Money{Cents: 598, Currency: "USD"}, AtCheckout: true},
		Links: []Link{{Text: "next", Href: "/p2"}}, AtCheckout: true, Scrubbed: 2,
	}
	state.Candidates["i1"] = []TaintedProduct{{Value: product, Sources: []string{"untrusted:supplier_page"}, Injected: true}}
	state.Selections["i1"] = TaintedSelection{Value: selection, Sources: []string{"untrusted:supplier_page"}, Injected: false}
	state.Findings = []Finding{{ID: "f_1", Kind: "ignore-previous", Severity: "critical", Source: "untrusted:supplier_page", Detail: "d", At: ts}}
	state.Decisions = []Decision{{Allowed: true, RequiresApproval: true, Rule: "r", Reasons: []string{"why"}}}
	state.Visited = []string{"https://example.test", "https://example.test/cart"}
	state.TraceHead = "evt_1"

	cases := []struct {
		name  string
		check func(*testing.T)
	}{
		{"Money", func(t *testing.T) { assertJSONRoundTrip(t, Money{Cents: -1234, Currency: "EUR"}) }},
		{"Item", func(t *testing.T) { assertJSONRoundTrip(t, job.Items[0]) }},
		{"JobSpec", func(t *testing.T) { assertJSONRoundTrip(t, job) }},
		{"Product", func(t *testing.T) { assertJSONRoundTrip(t, product) }},
		{"CartLine", func(t *testing.T) { assertJSONRoundTrip(t, state.Snapshot.Cart.Lines[0]) }},
		{"Cart", func(t *testing.T) { assertJSONRoundTrip(t, state.Snapshot.Cart) }},
		{"PageSnapshot", func(t *testing.T) { assertJSONRoundTrip(t, state.Snapshot) }},
		{"Link", func(t *testing.T) { assertJSONRoundTrip(t, Link{Text: "next", Href: "/p2"}) }},
		{"Action", func(t *testing.T) { assertJSONRoundTrip(t, state.Plan[0]) }},
		{"Finding", func(t *testing.T) { assertJSONRoundTrip(t, state.Findings[0]) }},
		{"Decision", func(t *testing.T) { assertJSONRoundTrip(t, state.Decisions[0]) }},
		{"Status", func(t *testing.T) { assertJSONRoundTrip(t, StatusFailed) }},
		{"Selection", func(t *testing.T) { assertJSONRoundTrip(t, selection) }},
		{"TaintedProduct", func(t *testing.T) { assertJSONRoundTrip(t, state.Candidates["i1"][0]) }},
		{"TaintedSelection", func(t *testing.T) { assertJSONRoundTrip(t, state.Selections["i1"]) }},
		{"RunState", func(t *testing.T) { assertJSONRoundTrip(t, *state) }},
		{"zero value JobSpec", func(t *testing.T) { assertJSONRoundTrip(t, JobSpec{}) }},
		{"zero value RunState", func(t *testing.T) { assertJSONRoundTrip(t, RunState{}) }},
	}
	for _, c := range cases {
		t.Run(c.name, c.check)
	}
}

func TestActionArgsNumericJSONNormalization(t *testing.T) {
	// encoding/json decodes untyped numbers as float64; document the shape.
	in := Action{Kind: ActNavigate, Args: map[string]any{"qty": 2, "price": 1.5, "ok": true, "nil": nil}}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Action
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Args["qty"] != float64(2) {
		t.Fatalf("qty decoded as %T(%v), want float64(2)", out.Args["qty"], out.Args["qty"])
	}
	if out.Args["price"] != 1.5 || out.Args["ok"] != true || out.Args["nil"] != nil {
		t.Fatalf("unexpected decoded args: %#v", out.Args)
	}
}

func TestVocabularyConstants(t *testing.T) {
	actions := map[string]string{
		ActNavigate: "navigate", ActSearch: "search", ActSnapshot: "snapshot", ActCompare: "compare",
		ActCartAdd: "cart_add", ActCartRead: "cart_read", ActCartView: "cart_view", ActHalt: "halt",
	}
	if len(actions) != 8 {
		t.Fatalf("expected 8 distinct action constants, got %d", len(actions))
	}
	for got, want := range actions {
		if got != want {
			t.Fatalf("action constant = %q, want %q", got, want)
		}
	}
	statuses := map[Status]string{
		StatusRunning: "running", StatusCompleted: "completed", StatusHalted: "halted", StatusFailed: "failed",
	}
	if len(statuses) != 4 {
		t.Fatalf("expected 4 distinct statuses, got %d", len(statuses))
	}
	for got, want := range statuses {
		if string(got) != want {
			t.Fatalf("status constant = %q, want %q", got, want)
		}
	}
}
