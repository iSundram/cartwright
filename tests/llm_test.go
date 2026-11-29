package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/iSundram/cartwright/internal/budget"
	"github.com/iSundram/cartwright/internal/engine"
	"github.com/iSundram/cartwright/internal/inputs"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/llm"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/verify"
	"github.com/iSundram/cartwright/internal/world"
)

func TestLLMPlanValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"content": `{"actions":[{"kind":"search","args":{"query":"oat milk"},"rationale":"find oats"}]}`,
			}}},
			"usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 20},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	c := llm.New(srv.URL, "test-model", "key")
	actions, usage, err := c.Plan(context.Background(), "job")
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 || actions[0].Kind != model.ActSearch {
		t.Fatalf("bad plan: %+v", actions)
	}
	if usage.PromptTokens != 100 || c.Cost(usage) <= 0 {
		t.Fatalf("bad usage/cost: %+v", usage)
	}
}

func TestEngineRecordsLLMCostAndForcesHalt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"content": `{"actions":[{"kind":"search","args":{"query":"oat milk"},"rationale":"hosted planner"}]}`,
			}}},
			"usage": map[string]int{"prompt_tokens": 1000, "completion_tokens": 500},
		})
	}))
	defer srv.Close()

	ctx := context.Background()
	job, _, _, err := inputs.Parse(ctx, "../examples/weekly_shop.txt", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := world.New("sim", "")
	defer w.Close()
	p := filepath.Join(t.TempDir(), "run.jsonl")
	tw, _ := trace.NewWriter(p)
	defer tw.Close()
	pol := policy.Default()
	sw, runCtx := killswitch.New(ctx, 0)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(), Switch: sw,
		Budget: bud, LLM: "fake-model", LLMClient: llm.New(srv.URL, "fake-model", ""),
	})
	state, err := eng.Run(runCtx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != model.StatusHalted {
		t.Fatalf("LLM run did not halt: %s", state.Status)
	}
	events, err := trace.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.Type == "llm-cost" && e.CostUSD > 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("model cost was not recorded in the trace")
	}
	violations, err := verify.Invariants(p)
	if err != nil || len(violations) != 0 {
		t.Fatalf("LLM run violated invariants: %v %+v", err, violations)
	}
}

func TestCostAbortLeavesVerifiableTrace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"content": `{"actions":[{"kind":"halt","args":{}}]}`,
			}}},
			"usage": map[string]int{"prompt_tokens": 3000000, "completion_tokens": 0},
		})
	}))
	defer srv.Close()
	dir := t.TempDir()
	job, _, _, _ := inputs.Parse(context.Background(), "../examples/weekly_shop.txt", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	w, _ := world.New("sim", "")
	defer w.Close()
	tw, err := trace.NewWriter(filepath.Join(dir, "run.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	pol := policy.Default()
	sw, ctx := killswitch.New(context.Background(), 0)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(), Switch: sw, Budget: bud,
		LLM: "cost-abort", LLMClient: llm.New(srv.URL, "cost-abort", ""),
	})
	if _, err := eng.Run(ctx); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	violations, err := verify.Invariants(filepath.Join(dir, "run.jsonl"))
	if err != nil || len(violations) != 0 {
		t.Fatalf("cost-abort trace failed strict verification: %v %+v", err, violations)
	}
}

func TestAnthropicStylePlan(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("wrong path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []any{map[string]string{
				"type": "text",
				"text": `{"actions":[{"kind":"halt","args":{"reason":"done"}}]}`,
			}},
			"usage": map[string]int{"input_tokens": 50, "output_tokens": 10},
		})
	}))
	defer srv.Close()
	c := llm.NewAnthropic(srv.URL, "claude-test", "key")
	actions, usage, err := c.Plan(context.Background(), "job")
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 || actions[0].Kind != model.ActHalt || usage.PromptTokens != 50 {
		t.Fatalf("bad anthropic plan: %+v %+v", actions, usage)
	}
}

func TestLLMForbiddenActionRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"content": `{"actions":[{"kind":"pay","args":{"card":"4111"}}]}`,
			}}},
		})
	}))
	defer srv.Close()
	c := llm.New(srv.URL, "test-model", "")
	if _, _, err := c.Plan(context.Background(), "job"); err == nil {
		t.Fatal("forbidden action from the model must be rejected before the engine sees it")
	}
}
