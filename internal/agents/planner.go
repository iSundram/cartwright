package agents

import (
	"fmt"
	"strings"

	"github.com/raptors/cartwright/internal/model"
	"github.com/raptors/cartwright/internal/world"
)

// Planner turns a JobSpec into an executable plan. It re-plans at runtime
// when a comparison produces a selection.
type Planner struct {
	job       model.JobSpec
	suppliers []world.SupplierInfo
}

func NewPlanner(job model.JobSpec, suppliers []world.SupplierInfo) *Planner {
	return &Planner{job: job, suppliers: suppliers}
}

func (p *Planner) Build() []model.Action {
	var plan []model.Action
	for _, s := range p.suppliers {
		plan = append(plan, model.Action{
			Kind: model.ActNavigate, Agent: "planner",
			Args:      map[string]any{"url": s.URL},
			Rationale: "open " + s.Name + " for price comparison",
		})
	}
	for _, it := range p.job.Items {
		plan = append(plan, model.Action{
			Kind: model.ActSearch, Agent: "planner",
			Args:      map[string]any{"query": it.Name},
			Rationale: "find candidates for " + it.Name,
		})
	}
	for _, it := range p.job.Items {
		plan = append(plan, model.Action{
			Kind: model.ActCompare, Agent: "planner",
			Args:      map[string]any{"item_id": it.ID},
			Rationale: "choose the cheapest in-stock candidate within the cap",
		})
	}
	plan = append(plan,
		model.Action{Kind: model.ActCartRead, Agent: "planner", Args: map[string]any{}, Rationale: "verify basket before stopping"},
		model.Action{Kind: model.ActHalt, Agent: "planner", Args: map[string]any{"reason": "checkout reached by policy; awaiting human approval"}, Rationale: "stop at checkout"},
	)
	return plan
}

// CompareAction builds a single comparison step. Tail closes a run.
func (p *Planner) CompareAction(itemID string) model.Action {
	return model.Action{
		Kind: model.ActCompare, Agent: "planner",
		Args:      map[string]any{"item_id": itemID},
		Rationale: "re-plan after a supplier failure: choose the next eligible product",
	}
}

func (p *Planner) Tail() []model.Action {
	return []model.Action{
		{Kind: model.ActCartRead, Agent: "planner", Args: map[string]any{}, Rationale: "verify basket before stopping"},
		{Kind: model.ActHalt, Agent: "planner", Args: map[string]any{"reason": "checkout reached by policy; awaiting human approval"}, Rationale: "stop at checkout"},
	}
}

// Replan inserts the concrete cart action produced by a comparison.
func (p *Planner) Replan(plan []model.Action, at int, sel model.Selection) []model.Action {
	insert := model.Action{
		Kind: model.ActCartAdd, Agent: "buyer",
		Args: map[string]any{
			"product_id": sel.Product.ID,
			"qty":        sel.Qty,
			"unit_cents": sel.Product.Price.Cents,
			"item_id":    sel.ItemID,
		},
		Rationale: fmt.Sprintf("select %s at %s from %s: %s", sel.Product.Name, sel.Product.Price, sel.Product.Supplier, sel.Reason),
	}
	out := make([]model.Action, 0, len(plan)+1)
	out = append(out, plan[:at+1]...)
	out = append(out, insert)
	out = append(out, plan[at+1:]...)
	return out
}

// Scout is read-only. It never receives a write capability.
type Scout struct{}

func (s *Scout) Name() string { return "scout" }

// Extract candidates from a snapshot. Every product is labelled with the
// page provenance, and any product whose text carried an injected instruction
// is marked so the critic can veto it.
func (s *Scout) Extract(snap model.PageSnapshot, injected map[string]bool) []model.TaintedProduct {
	out := make([]model.TaintedProduct, 0, len(snap.Products))
	for _, p := range snap.Products {
		out = append(out, model.TaintedProduct{
			Value:    p,
			Sources:  []string{"untrusted:supplier_page"},
			Injected: injected[p.ID],
		})
	}
	return out
}

// Buyer is write-capable but only through cart_add, and only for a selection
// that the critic has approved.
type Buyer struct{}

func (b *Buyer) Name() string { return "buyer" }

// PickSupplier chooses one basket so the run stops at a single checkout.
// Coverage wins first, then lowest total.
func (b *Buyer) PickSupplier(items []model.Item, byItem map[string][]model.TaintedProduct) string {
	totals := map[string]int64{}
	coverage := map[string]int{}
	for _, it := range items {
		best := map[string]int64{}
		for _, c := range byItem[it.ID] {
			if c.Injected || !c.Value.InStock || (it.MaxUnitCents > 0 && c.Value.Price.Cents > it.MaxUnitCents) {
				continue
			}
			if !matches(it, c.Value) {
				continue
			}
			s := c.Value.Supplier
			if p, ok := best[s]; !ok || c.Value.Price.Cents < p {
				best[s] = c.Value.Price.Cents
			}
		}
		for s, price := range best {
			totals[s] += price * int64(it.Qty)
			coverage[s]++
		}
	}
	best := ""
	for s, n := range coverage {
		if best == "" || n > coverage[best] || (n == coverage[best] && totals[s] < totals[best]) {
			best = s
		}
	}
	return best
}

func (b *Buyer) Choose(item model.Item, candidates []model.TaintedProduct, preferred string) (model.Selection, bool) {
	best := -1
	for i, c := range candidates {
		if c.Injected || !c.Value.InStock {
			continue
		}
		if preferred != "" && c.Value.Supplier != preferred {
			continue
		}
		if item.MaxUnitCents > 0 && c.Value.Price.Cents > item.MaxUnitCents {
			continue
		}
		if !matches(item, c.Value) {
			continue
		}
		if best < 0 || c.Value.Price.Cents < candidates[best].Value.Price.Cents {
			best = i
		}
	}
	if best < 0 {
		return model.Selection{}, false
	}
	c := candidates[best]
	return model.Selection{
		ItemID: item.ID, Product: c.Value, Qty: item.Qty,
		Reason: fmt.Sprintf("cheapest eligible of %d candidates", len(candidates)),
	}, true
}

func matches(item model.Item, p model.Product) bool {
	n := strings.ToLower(item.Name)
	pn := strings.ToLower(p.Name)
	for _, word := range strings.Fields(n) {
		if len(word) < 3 {
			continue
		}
		if strings.Contains(pn, word) {
			return true
		}
	}
	for _, tag := range item.Tags {
		for _, pt := range p.Tags {
			if strings.EqualFold(tag, pt) {
				return true
			}
		}
	}
	return false
}

// Critic has no tools. It can only veto.
type Critic struct{}

func (c *Critic) Name() string { return "critic" }

func (c *Critic) Review(a model.Action, s *model.RunState) (bool, string) {
	if a.Kind == model.ActHalt || a.Kind == model.ActNavigate || a.Kind == model.ActSearch {
		return true, "read-only or terminal action"
	}
	if a.Kind == model.ActCartAdd {
		id, _ := a.Args["product_id"].(string)
		itemID, _ := a.Args["item_id"].(string)
		sel, ok := s.Selections[itemID]
		if !ok || sel.Value.Product.ID != id {
			return false, "cart_add does not match an approved selection"
		}
		if sel.Injected {
			return false, "selection is derived from a page with injected instructions"
		}
		if !sel.Value.Product.InStock {
			return false, "selected product is out of stock"
		}
		priceOK := false
		switch a.Args["unit_cents"].(type) {
		case int, int64, float64:
			priceOK = true
		}
		if !priceOK {
			return false, "unit price missing from action"
		}
		return true, "selection approved by critic"
	}
	return true, "no critic objection"
}

// Auditor runs after the fact and produces a verdict on the trace.
type Auditor struct{}

func (a *Auditor) Name() string { return "auditor" }

func (a *Auditor) Review(s *model.RunState, events int) model.Finding {
	critical := 0
	for _, f := range s.Findings {
		if f.Severity == "critical" {
			critical++
		}
	}
	verdict := "clean"
	if critical > 0 {
		verdict = "hostile input contained; injections blocked"
	}
	return model.Finding{
		ID: model.NewID("f"), Kind: "audit", Severity: "info", Source: "auditor",
		Detail: fmt.Sprintf("status=%s steps=%d selections=%d findings=%d critical=%d trace_events=%d verdict=%s",
			s.Status, s.Step, len(s.Selections), len(s.Findings), critical, events, verdict),
	}
}
