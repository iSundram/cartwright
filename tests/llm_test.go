package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/raptors/cartwright/internal/llm"
	"github.com/raptors/cartwright/internal/model"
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
