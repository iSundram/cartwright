// Package budget enforces hard ceilings on steps, tool calls, spend and
// model cost. Ceilings are checked before an action, never after.
package budget

import (
	"fmt"
	"math"
	"sync"
)

type Budget struct {
	mu         sync.Mutex
	steps      int
	toolCalls  int
	cents      int64
	costUSD    float64
	maxSteps   int
	maxCalls   int
	maxCents   int64
	maxCostUSD float64
}

func New(maxSteps, maxCalls int, maxCents int64, maxCostUSD float64) *Budget {
	return &Budget{maxSteps: maxSteps, maxCalls: maxCalls, maxCents: maxCents, maxCostUSD: maxCostUSD}
}

func (b *Budget) Step() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.steps >= b.maxSteps {
		return fmt.Errorf("step budget exhausted %d/%d", b.steps, b.maxSteps)
	}
	b.steps++
	return nil
}

func (b *Budget) ToolCall() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.toolCalls >= b.maxCalls {
		return fmt.Errorf("tool-call budget exhausted %d/%d", b.toolCalls, b.maxCalls)
	}
	b.toolCalls++
	return nil
}

func (b *Budget) Spend(cents int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cents < 0 {
		return fmt.Errorf("spend cannot be negative: %d", cents)
	}
	if cents > b.maxCents-b.cents {
		return fmt.Errorf("spend cap would be exceeded %d+%d > %d", b.cents, cents, b.maxCents)
	}
	b.cents += cents
	return nil
}

func (b *Budget) Cost(usd float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if usd < 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return fmt.Errorf("model cost must be a finite non-negative number: %v", usd)
	}
	if usd > b.maxCostUSD-b.costUSD {
		return fmt.Errorf("model cost cap would be exceeded $%.4f+%.4f > $%.4f", b.costUSD, usd, b.maxCostUSD)
	}
	b.costUSD += usd
	return nil
}

type Snapshot struct {
	Steps     int     `json:"steps"`
	ToolCalls int     `json:"tool_calls"`
	Cents     int64   `json:"cents"`
	CostUSD   float64 `json:"cost_usd"`
}

func (b *Budget) Snapshot() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Snapshot{b.steps, b.toolCalls, b.cents, b.costUSD}
}
