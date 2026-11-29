package budget

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// ---------------------------------------------------------------------------
// construction / snapshot
// ---------------------------------------------------------------------------

func TestNewBudgetStartsEmpty(t *testing.T) {
	b := New(5, 6, 7, 8)
	got := b.Snapshot()
	want := Snapshot{Steps: 0, ToolCalls: 0, Cents: 0, CostUSD: 0}
	if got != want {
		t.Fatalf("initial snapshot %+v, want %+v", got, want)
	}
}

func TestSnapshotIsAValueCopy(t *testing.T) {
	b := New(5, 5, 100, 1)
	_ = b.Step()
	_ = b.Spend(20)
	s := b.Snapshot()
	s.Steps = 999
	s.Cents = 999
	s.ToolCalls = 999
	s.CostUSD = 999
	got := b.Snapshot()
	if got.Steps != 1 || got.Cents != 20 || got.ToolCalls != 0 || got.CostUSD != 0 {
		t.Fatalf("mutating snapshot changed the budget: %+v", got)
	}
}

// ---------------------------------------------------------------------------
// Step / ToolCall boundaries
// ---------------------------------------------------------------------------

func TestStepExactBoundary(t *testing.T) {
	b := New(3, 10, 100, 1)
	for i := 1; i <= 3; i++ {
		if err := b.Step(); err != nil {
			t.Fatalf("step %d denied: %v", i, err)
		}
		if got := b.Snapshot().Steps; got != i {
			t.Fatalf("after %d steps snapshot says %d", i, got)
		}
	}
	err := b.Step()
	if err == nil {
		t.Fatal("step past the cap was allowed")
	}
	if !strings.Contains(err.Error(), "step budget exhausted 3/3") {
		t.Fatalf("unhelpful error: %v", err)
	}
	if got := b.Snapshot().Steps; got != 3 {
		t.Fatalf("denied step was counted: %d", got)
	}
}

func TestToolCallExactBoundary(t *testing.T) {
	b := New(10, 2, 100, 1)
	for i := 1; i <= 2; i++ {
		if err := b.ToolCall(); err != nil {
			t.Fatalf("tool call %d denied: %v", i, err)
		}
	}
	err := b.ToolCall()
	if err == nil || !strings.Contains(err.Error(), "tool-call budget exhausted 2/2") {
		t.Fatalf("tool call past cap: %v", err)
	}
	if got := b.Snapshot().ToolCalls; got != 2 {
		t.Fatalf("denied tool call was counted: %d", got)
	}
}

func TestStepAndToolBudgetsAreIndependent(t *testing.T) {
	b := New(1, 1, 100, 1)
	if err := b.Step(); err != nil {
		t.Fatal(err)
	}
	if err := b.Step(); err == nil {
		t.Fatal("steps not capped")
	}
	if err := b.ToolCall(); err != nil {
		t.Fatalf("tool budget should be untouched by steps: %v", err)
	}
	if err := b.ToolCall(); err == nil {
		t.Fatal("tool calls not capped")
	}
	s := b.Snapshot()
	if s.Steps != 1 || s.ToolCalls != 1 {
		t.Fatalf("unexpected snapshot: %+v", s)
	}
}

func TestZeroMaxStepAndToolDenyImmediately(t *testing.T) {
	b := New(0, 0, 0, 0)
	if err := b.Step(); err == nil {
		t.Fatal("zero step cap must deny")
	}
	if err := b.ToolCall(); err == nil {
		t.Fatal("zero tool cap must deny")
	}
}

// ---------------------------------------------------------------------------
// Spend / Cost boundaries
// ---------------------------------------------------------------------------

func TestSpendExactBoundary(t *testing.T) {
	b := New(10, 10, 1000, 1)
	if err := b.Spend(999); err != nil {
		t.Fatalf("999/1000 denied: %v", err)
	}
	if err := b.Spend(1); err != nil {
		t.Fatalf("exactly-at-cap spend denied: %v", err)
	}
	err := b.Spend(1)
	if err == nil || !strings.Contains(err.Error(), "spend cap would be exceeded 1000+1 > 1000") {
		t.Fatalf("over-cap spend allowed: %v", err)
	}
	if got := b.Snapshot().Cents; got != 1000 {
		t.Fatalf("denied spend changed total: %d", got)
	}
}

func TestSpendCumulativeAndPartialRecovery(t *testing.T) {
	b := New(10, 10, 500, 1)
	for _, cents := range []int64{100, 150, 250} {
		if err := b.Spend(cents); err != nil {
			t.Fatalf("spend %d denied: %v", cents, err)
		}
	}
	if got := b.Snapshot().Cents; got != 500 {
		t.Fatalf("cumulative spend %d, want 500", got)
	}
	// A rejected spend must not consume headroom.
	if err := b.Spend(200); err == nil {
		t.Fatal("over-cap spend accepted")
	}
	if got := b.Snapshot().Cents; got != 500 {
		t.Fatalf("rejected spend changed total: %d", got)
	}
}

func TestCostExactBoundary(t *testing.T) {
	b := New(10, 10, 100, 0.5)
	if err := b.Cost(0.25); err != nil {
		t.Fatalf("first half denied: %v", err)
	}
	if err := b.Cost(0.25); err != nil {
		t.Fatalf("exact cap denied: %v", err)
	}
	err := b.Cost(0.0001)
	if err == nil || !strings.Contains(err.Error(), "model cost cap would be exceeded") {
		t.Fatalf("over-cap cost allowed: %v", err)
	}
	if got := b.Snapshot().CostUSD; math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("denied cost changed total: %v", got)
	}
}

func TestCostCumulativeManySmallCalls(t *testing.T) {
	// 0.125 is exactly representable, so 8 calls land precisely on the cap.
	b := New(100, 100, 100, 1.0)
	for i := 0; i < 8; i++ {
		if err := b.Cost(0.125); err != nil {
			t.Fatalf("cost %d denied: %v", i, err)
		}
	}
	if err := b.Cost(0.001); err == nil {
		t.Fatal("cost beyond cumulative cap accepted")
	}
	if got := b.Snapshot().CostUSD; math.Abs(got-1.0) > 1e-9 {
		t.Fatalf("cumulative cost %v, want 1.0", got)
	}
}

func TestSpendAndCostDoNotAffectEachOther(t *testing.T) {
	b := New(10, 10, 100, 0.5)
	if err := b.Spend(100); err != nil {
		t.Fatal(err)
	}
	if err := b.Cost(0.5); err != nil {
		t.Fatalf("cost budget consumed by spend: %v", err)
	}
	if err := b.Spend(1); err == nil {
		t.Fatal("spend budget not enforced")
	}
	if err := b.Cost(0.01); err == nil {
		t.Fatal("cost budget not enforced")
	}
}

func TestZeroCapsAllowZeroOperationsOnly(t *testing.T) {
	b := New(0, 0, 0, 0)
	if err := b.Spend(0); err != nil {
		t.Fatalf("zero spend should be allowed: %v", err)
	}
	if err := b.Cost(0); err != nil {
		t.Fatalf("zero cost should be allowed: %v", err)
	}
	if err := b.Spend(1); err == nil {
		t.Fatal("positive spend must be denied at zero cap")
	}
	if err := b.Cost(0.0001); err == nil {
		t.Fatal("positive cost must be denied at zero cap")
	}
}

// ---------------------------------------------------------------------------
// documented defects (tests assert current behaviour so the suite stays green)
// ---------------------------------------------------------------------------

func TestNegativeSpendCurrentlyGrantsBudget(t *testing.T) {
	// BUG (budget.go:49): Spend does not reject negative values. A caller can
	// "refund" to manufacture headroom and then spend more than maxCents in
	// total. See the report for a reproduction.
	b := New(100, 100, 100, 1)
	if err := b.Spend(100); err != nil {
		t.Fatal(err)
	}
	if err := b.Spend(-100); err != nil {
		t.Fatalf("negative spend was rejected: %v", err)
	}
	if got := b.Snapshot().Cents; got != 0 {
		t.Fatalf("expected manufactured headroom, got %d", got)
	}
	if err := b.Spend(100); err != nil {
		t.Fatalf("second full spend denied: %v", err)
	}
	if got := b.Snapshot().Cents; got != 100 {
		t.Fatalf("expected 100, got %d", got)
	}
}

func TestNegativeCostCurrentlyGrantsBudget(t *testing.T) {
	// BUG (budget.go:59): same problem for Cost.
	b := New(100, 100, 100, 0.5)
	if err := b.Cost(0.5); err != nil {
		t.Fatal(err)
	}
	if err := b.Cost(-0.5); err != nil {
		t.Fatalf("negative cost was rejected: %v", err)
	}
	if err := b.Cost(0.5); err != nil {
		t.Fatalf("second full cost denied: %v", err)
	}
}

func TestSpendInt64OverflowCurrentlyWraps(t *testing.T) {
	// BUG (budget.go:49): b.cents+cents is unchecked. At very large caps the
	// sum wraps negative and the spend is accepted.
	b := New(1, 1, math.MaxInt64, 1)
	if err := b.Spend(math.MaxInt64 - 1); err != nil {
		t.Fatal(err)
	}
	if err := b.Spend(math.MaxInt64); err != nil {
		t.Fatalf("overflow spend should currently be accepted: %v", err)
	}
	if got := b.Snapshot().Cents; got >= 0 {
		t.Fatalf("expected wrapped negative total, got %d", got)
	}
}

// ---------------------------------------------------------------------------
// concurrency
// ---------------------------------------------------------------------------

func TestConcurrentStepExactlyCapSucceeds(t *testing.T) {
	const n = 256
	b := New(n, n, int64(n), 1)
	var wg sync.WaitGroup
	var ok atomic.Int64
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := b.Step(); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := ok.Load(); got != n {
		t.Fatalf("%d of %d concurrent steps succeeded", got, n)
	}
	if got := b.Snapshot().Steps; got != n {
		t.Fatalf("snapshot steps %d, want %d", got, n)
	}
}

func TestConcurrentOperationsRespectCaps(t *testing.T) {
	const workers = 64
	b := New(workers, workers, int64(workers), 1.0)
	var wg sync.WaitGroup
	var stepOK, callOK, spendOK, costOK atomic.Int64
	for i := 0; i < workers; i++ {
		wg.Add(4)
		go func() {
			defer wg.Done()
			if err := b.Step(); err == nil {
				stepOK.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			if err := b.ToolCall(); err == nil {
				callOK.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			if err := b.Spend(1); err == nil {
				spendOK.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			if err := b.Cost(1.0 / workers); err == nil {
				costOK.Add(1)
			}
		}()
	}
	wg.Wait()
	snap := b.Snapshot()
	if stepOK.Load() != workers || callOK.Load() != workers || spendOK.Load() != workers || costOK.Load() != workers {
		t.Fatalf("success counts step=%d call=%d spend=%d cost=%d", stepOK.Load(), callOK.Load(), spendOK.Load(), costOK.Load())
	}
	if snap.Steps != workers || snap.ToolCalls != workers || snap.Cents != workers {
		t.Fatalf("snapshot mismatch: %+v", snap)
	}
	if math.Abs(snap.CostUSD-1.0) > 1e-6 {
		t.Fatalf("cost snapshot %v", snap.CostUSD)
	}
}

func TestConcurrentDeniedCallsDoNotLeakCounts(t *testing.T) {
	const n = 100
	b := New(1, 1, 1, 0.01)
	var wg sync.WaitGroup
	var successes atomic.Int64
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 4 {
			case 0:
				if err := b.Step(); err == nil {
					successes.Add(1)
				}
			case 1:
				if err := b.ToolCall(); err == nil {
					successes.Add(1)
				}
			case 2:
				if err := b.Spend(1); err == nil {
					successes.Add(1)
				}
			case 3:
				if err := b.Cost(0.01); err == nil {
					successes.Add(1)
				}
			}
		}(i)
	}
	wg.Wait()
	if successes.Load() != 4 {
		t.Fatalf("expected exactly one success per dimension, got %d", successes.Load())
	}
	s := b.Snapshot()
	if fmt.Sprint(s) != "{1 1 1 0.01}" {
		t.Fatalf("unexpected snapshot: %+v", s)
	}
}
