// Package model holds the vocabulary shared by every part of Cartwright.
// Nothing in this package imports anything else in the project.
package model

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Money is integer cents. Floats never touch a price in this codebase.
type Money struct {
	Cents    int64  `json:"cents"`
	Currency string `json:"currency"`
}

func (m Money) String() string {
	magnitude := uint64(m.Cents)
	sign := ""
	if m.Cents < 0 {
		sign = "-"
		// Negate via uint64 so math.MinInt64 does not overflow.
		magnitude = uint64(-(m.Cents + 1)) + 1
	}
	return fmt.Sprintf("%s%s%d.%02d", m.Currency, sign, magnitude/100, magnitude%100)
}

func (m Money) Add(o Money) Money {
	return Money{Cents: m.Cents + o.Cents, Currency: m.Currency}
}

func (m Money) Less(o Money) bool { return m.Cents < o.Cents }

// Item is one line of the shopping list.
type Item struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Qty          int      `json:"qty"`
	MaxUnitCents int64    `json:"max_unit_cents"`
	Brand        string   `json:"brand,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

// JobSpec is the normalised result of any input adapter.
// All free-text fields inside it are tainted by the adapter that created them.
type JobSpec struct {
	ID          string    `json:"id"`
	Source      string    `json:"source"`
	Items       []Item    `json:"items"`
	MaxTotal    Money     `json:"max_total"`
	Deadline    time.Time `json:"deadline,omitempty"`
	Preferences string    `json:"preferences,omitempty"` // untrusted natural language
	CreatedAt   time.Time `json:"created_at"`
}

var (
	// Ten or more digits (optionally grouped by single spaces/dashes) is a
	// card or account number. Eight digits also matches an ISO date, so dates
	// and short hex identifiers stay readable in audit artifacts.
	longNumber = regexp.MustCompile(`[0-9](?:[ .-]?[0-9]){9,}`)
	secretKV   = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|password)=[A-Za-z0-9]{8,}`)
)

// Redact removes long digit runs (card numbers, account numbers, tokens)
// from anything written to an audit artifact. Timestamps and prices are
// unaffected because they use separators other than plain spaces.
func Redact(s string) string {
	s = longNumber.ReplaceAllString(s, "[REDACTED]")
	return secretKV.ReplaceAllString(s, "${1}=[REDACTED]")
}

func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// Product is a structured extraction from a supplier page.
// Raw is the source text it came from and is always tainted.
type Product struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Supplier   string   `json:"supplier"`
	URL        string   `json:"url"`
	Price      Money    `json:"price"`
	InStock    bool     `json:"in_stock"`
	Tags       []string `json:"tags,omitempty"`
	Raw        string   `json:"raw,omitempty"`
	Selector   string   `json:"selector"`
	Popularity int      `json:"popularity,omitempty"`
}

// Cart is the live state of the basket on one supplier site.
type Cart struct {
	Supplier   string     `json:"supplier"`
	Lines      []CartLine `json:"lines"`
	Total      Money      `json:"total"`
	AtCheckout bool       `json:"at_checkout"`
}

type CartLine struct {
	ProductID string `json:"product_id"`
	Name      string `json:"name"`
	Qty       int    `json:"qty"`
	Unit      Money  `json:"unit"`
}

// PageSnapshot is the sanitised view of a page handed to the agents.
// Text is deliberately untrusted and is never used as an instruction.
type PageSnapshot struct {
	URL        string    `json:"url"`
	Supplier   string    `json:"supplier"`
	Title      string    `json:"title"`
	Text       string    `json:"text"`
	Products   []Product `json:"products"`
	Cart       Cart      `json:"cart"`
	Links      []Link    `json:"links"`
	AtCheckout bool      `json:"at_checkout"`
	Scrubbed   int       `json:"scrubbed"`
}

type Link struct {
	Text string `json:"text"`
	Href string `json:"href"`
}

// Action is the only thing an agent is allowed to propose.
// The set of Kind values is closed; there is no "click whatever" or "run JS".
type Action struct {
	Kind      string         `json:"kind"`
	Args      map[string]any `json:"args"`
	Rationale string         `json:"rationale"`
	Agent     string         `json:"agent"`
}

const (
	ActNavigate = "navigate"
	ActSearch   = "search"
	ActSnapshot = "snapshot"
	ActCompare  = "compare"
	ActCartAdd  = "cart_add"
	ActCartRead = "cart_read"
	ActCartView = "cart_view"
	ActHalt     = "halt"
)

// Finding is a security observation, not an error.
type Finding struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Severity string    `json:"severity"` // info, warn, critical
	Source   string    `json:"source"`
	Detail   string    `json:"detail"`
	At       time.Time `json:"at"`
}

func (f Finding) String() string {
	return fmt.Sprintf("[%s] %s: %s", strings.ToUpper(f.Severity), f.Kind, f.Detail)
}

// Decision is the output of the policy engine for one proposed action.
type Decision struct {
	Allowed          bool     `json:"allowed"`
	RequiresApproval bool     `json:"requires_approval"`
	Rule             string   `json:"rule"`
	Reasons          []string `json:"reasons"`
}

// Status is the terminal state of a run.
type Status string

const (
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusHalted    Status = "halted"
	StatusFailed    Status = "failed"
)

// Selection is a chosen product for an item.
type Selection struct {
	ItemID  string  `json:"item_id"`
	Product Product `json:"product"`
	Qty     int     `json:"qty"`
	Reason  string  `json:"reason"`
}

// RunState is the complete world-view of one run.
type RunState struct {
	Job        JobSpec                     `json:"job"`
	Plan       []Action                    `json:"plan"`
	Executed   []Action                    `json:"executed"`
	Step       int                         `json:"step"`
	Status     Status                      `json:"status"`
	CurrentURL string                      `json:"current_url"`
	Snapshot   PageSnapshot                `json:"snapshot"`
	Candidates map[string][]TaintedProduct `json:"candidates"`
	Selections map[string]TaintedSelection `json:"selections"`
	Findings   []Finding                   `json:"findings"`
	Decisions  []Decision                  `json:"decisions"`
	Visited    []string                    `json:"visited"`
	StartedAt  time.Time                   `json:"started_at"`
	TraceHead  string                      `json:"trace_head"`
	// SpentCents is the run-wide total of successful cart writes across all
	// suppliers. Snapshot.Cart.Total is only one supplier's basket.
	SpentCents int64 `json:"spent_cents"`
	// Observed holds every product seen at any supplier, including near
	// misses. It is persisted so a resumed run can still disclose a
	// substitution decided before the checkpoint.
	Observed []TaintedProduct `json:"observed"`
}

// TaintedProduct / TaintedSelection are aliases kept here to avoid an import
// cycle between model and taint. The real generic lives in internal/taint and
// these concrete wrappers are what the engine stores.
type TaintedProduct struct {
	Value    Product  `json:"value"`
	Sources  []string `json:"sources"`
	Injected bool     `json:"injected"`
}

type TaintedSelection struct {
	Value    Selection `json:"value"`
	Sources  []string  `json:"sources"`
	Injected bool      `json:"injected"`
}

func NewRunState(job JobSpec) *RunState {
	return &RunState{
		Job:        job,
		Status:     StatusRunning,
		Candidates: map[string][]TaintedProduct{},
		Selections: map[string]TaintedSelection{},
		StartedAt:  time.Now(),
	}
}
