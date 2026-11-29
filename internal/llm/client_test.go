package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/model"
)

func TestClientConstructors(t *testing.T) {
	c := New("http://example.test///", "gpt-test", "secret")
	if c.BaseURL != "http://example.test" {
		t.Fatalf("BaseURL = %q", c.BaseURL)
	}
	if c.Provider != "openai" || c.Model != "gpt-test" || c.APIKey != "secret" {
		t.Fatalf("client fields = %+v", c)
	}
	if c.CostPer1MIn != 0.25 || c.CostPer1MOut != 2.0 {
		t.Fatalf("openai pricing = %v/%v", c.CostPer1MIn, c.CostPer1MOut)
	}
	if c.HTTP == nil || c.HTTP.Timeout != 45*time.Second || c.Retry.Attempts != 3 {
		t.Fatalf("http/retry defaults = %+v %+v", c.HTTP, c.Retry)
	}
	a := NewAnthropic("http://example.test/", "claude-test", "key")
	if a.Provider != "anthropic" || a.BaseURL != "http://example.test" {
		t.Fatalf("anthropic fields = %+v", a)
	}
	if a.CostPer1MIn != 3.0 || a.CostPer1MOut != 15.0 {
		t.Fatalf("anthropic pricing = %v/%v", a.CostPer1MIn, a.CostPer1MOut)
	}
}

func openAIContent(content string, usage Usage) any {
	return map[string]any{
		"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		"usage":   map[string]int{"prompt_tokens": usage.PromptTokens, "completion_tokens": usage.CompletionTokens},
	}
}

func TestPlanOpenAIRequestAndResponse(t *testing.T) {
	var gotPath, gotMethod, gotType, gotAuth string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		gotType, gotAuth = r.Header.Get("Content-Type"), r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body is not JSON: %v", err)
		}
		_ = json.NewEncoder(w).Encode(openAIContent(`{"actions":[{"kind":"search","args":{"query":"oat milk"},"rationale":"find oats"},{"kind":"halt","args":{"reason":"done"}}]}`, Usage{PromptTokens: 100, CompletionTokens: 20}))
	}))
	defer srv.Close()

	c := New(srv.URL, "test-model", "key-123")
	actions, usage, err := c.Plan(context.Background(), "buy oat milk")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/chat/completions" || gotMethod != http.MethodPost {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
	if gotType != "application/json" || gotAuth != "Bearer key-123" {
		t.Fatalf("headers = %q / %q", gotType, gotAuth)
	}
	if body["model"] != "test-model" || body["temperature"] != float64(0) {
		t.Fatalf("body = %+v", body)
	}
	rf, ok := body["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_object" {
		t.Fatalf("response_format = %v", body["response_format"])
	}
	msgs, ok := body["messages"].([]any)
	if !ok || len(msgs) != 2 {
		t.Fatalf("messages = %v", body["messages"])
	}
	sys, _ := msgs[0].(map[string]any)
	usr, _ := msgs[1].(map[string]any)
	if sys["role"] != "system" || !strings.Contains(fmt.Sprint(sys["content"]), "never pay") {
		t.Fatalf("system message = %v", sys)
	}
	if usr["role"] != "user" || usr["content"] != "buy oat milk" {
		t.Fatalf("user message = %v", usr)
	}
	if len(actions) != 2 {
		t.Fatalf("actions = %+v", actions)
	}
	if actions[0].Kind != model.ActSearch || actions[0].Args["query"] != "oat milk" || actions[0].Rationale != "find oats" {
		t.Fatalf("action 0 = %+v", actions[0])
	}
	if actions[0].Agent != "llm-planner" || actions[1].Agent != "llm-planner" || actions[1].Kind != model.ActHalt {
		t.Fatalf("actions = %+v", actions)
	}
	if usage.PromptTokens != 100 || usage.CompletionTokens != 20 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestPlanOmitsAuthHeaderWithoutKey(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(openAIContent(`{"actions":[{"kind":"halt","args":{}}]}`, Usage{}))
	}))
	defer srv.Close()
	if _, _, err := New(srv.URL, "m", "").Plan(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		t.Fatalf("unexpected Authorization header %q", auth)
	}
}

func TestPlanStripFencesAndNilArgs(t *testing.T) {
	var content string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(openAIContent(content, Usage{PromptTokens: 7, CompletionTokens: 3}))
	}))
	defer srv.Close()
	c := New(srv.URL, "m", "")
	for _, cased := range []struct {
		name string
		body string
		kind string
	}{
		{"json fence", "```json\n{\"actions\":[{\"kind\":\"navigate\"}]}\n```", model.ActNavigate},
		{"plain fence", "```\n{\"actions\":[{\"kind\":\"cart_read\"}]}\n```", model.ActCartRead},
		{"surrounding whitespace", "  \n{\"actions\":[{\"kind\":\"snapshot\"}]}\n ", model.ActSnapshot},
	} {
		t.Run(cased.name, func(t *testing.T) {
			content = cased.body
			actions, usage, err := c.Plan(context.Background(), "p")
			if err != nil {
				t.Fatal(err)
			}
			if len(actions) != 1 || actions[0].Kind != cased.kind {
				t.Fatalf("actions = %+v", actions)
			}
			if actions[0].Args == nil || len(actions[0].Args) != 0 {
				t.Fatalf("nil args must become an empty map: %+v", actions[0])
			}
			if usage.PromptTokens != 7 || c.Cost(usage) <= 0 {
				t.Fatalf("usage/cost = %+v %v", usage, c.Cost(usage))
			}
		})
	}
}

func TestPlanAnthropicShapeAndPricing(t *testing.T) {
	var gotPath string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []any{map[string]string{"type": "text", "text": `{"actions":[{"kind":"halt","args":{"reason":"done"},"rationale":"finished"}]}`}},
			"usage":   map[string]int{"input_tokens": 50, "output_tokens": 10},
		})
	}))
	defer srv.Close()
	c := NewAnthropic(srv.URL+"/", "claude-test", "key")
	actions, usage, err := c.Plan(context.Background(), "buy coffee")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("path = %q", gotPath)
	}
	if body["model"] != "claude-test" || body["max_tokens"] != float64(1024) || body["system"] != systemPrompt {
		t.Fatalf("anthropic body = %+v", body)
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v", body["messages"])
	}
	m, _ := msgs[0].(map[string]any)
	if m["role"] != "user" || m["content"] != "buy coffee" {
		t.Fatalf("message = %v", m)
	}
	if len(actions) != 1 || actions[0].Kind != model.ActHalt || actions[0].Rationale != "finished" || actions[0].Agent != "llm-planner" {
		t.Fatalf("actions = %+v", actions)
	}
	if usage.PromptTokens != 50 || usage.CompletionTokens != 10 {
		t.Fatalf("usage = %+v", usage)
	}
	want := 50.0/1e6*3.0 + 10.0/1e6*15.0
	if diff := c.Cost(usage) - want; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("Cost = %v, want %v", c.Cost(usage), want)
	}
}

func TestClosedActionKindAllowlist(t *testing.T) {
	var content string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(openAIContent(content, Usage{}))
	}))
	defer srv.Close()
	c := New(srv.URL, "m", "")
	allowed := []string{
		model.ActNavigate, model.ActSearch, model.ActSnapshot, model.ActCompare,
		model.ActCartAdd, model.ActCartRead, model.ActHalt,
	}
	for _, k := range allowed {
		t.Run("allowed_"+k, func(t *testing.T) {
			content = fmt.Sprintf(`{"actions":[{"kind":%q,"args":{}}]}`, k)
			actions, _, err := c.Plan(context.Background(), "p")
			if err != nil || len(actions) != 1 || actions[0].Kind != k {
				t.Fatalf("kind %s: actions=%+v err=%v", k, actions, err)
			}
		})
	}
	// cart_view is a planner-internal action, not part of the model's closed set.
	forbidden := []string{"pay", "checkout", "delete", "send", "execute_js", "click", "cart_view", "NAVIGATE", "teleport", ""}
	for _, k := range forbidden {
		t.Run("forbidden_"+k, func(t *testing.T) {
			content = fmt.Sprintf(`{"actions":[{"kind":%q,"args":{}}]}`, k)
			actions, _, err := c.Plan(context.Background(), "p")
			if err == nil || !strings.Contains(err.Error(), "forbidden action") {
				t.Fatalf("kind %s was not rejected: actions=%+v err=%v", k, actions, err)
			}
			if actions != nil {
				t.Fatalf("partial actions returned after rejection: %+v", actions)
			}
		})
	}
}

func TestMalformedResponsesAndFailures(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		cancel    bool
		nilClient bool
		emptyURL  bool
		wantErr   string
		wantUsage bool
	}{
		{"empty choices", 200, `{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2}}`, false, false, false, "no choices", true},
		{"content not json", 200, `{"choices":[{"message":{"content":"not json"}}]}`, false, false, false, "not valid JSON", false},
		{"empty actions", 200, `{"choices":[{"message":{"content":"{\"actions\":[]}"}}]}`, false, false, false, "plan was empty", false},
		{"missing actions key", 200, `{"choices":[{"message":{"content":"{}"}}]}`, false, false, false, "plan was empty", false},
		{"bad response json", 200, `{broken`, false, false, false, "", false},
		{"http 400", 400, `bad request body`, false, false, false, "LLM returned 400", false},
		{"http 503", 503, `service unavailable`, false, false, false, "LLM returned 503", false},
		{"cancelled context", 200, `{}`, true, false, false, "context canceled", false},
		{"nil client", 0, "", false, true, false, "no LLM base URL", false},
		{"empty base URL", 0, "", false, false, true, "no LLM base URL", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.status != 0 {
					w.WriteHeader(c.status)
				}
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			client := New(srv.URL, "m", "")
			if c.nilClient {
				client = nil
			}
			if c.emptyURL {
				client.BaseURL = ""
			}
			ctx := context.Background()
			if c.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			actions, usage, err := client.Plan(ctx, "p")
			if err == nil {
				t.Fatalf("expected error, got actions=%+v", actions)
			}
			if c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("error %q does not contain %q", err, c.wantErr)
			}
			if actions != nil {
				t.Fatalf("actions returned with an error: %+v", actions)
			}
			if c.wantUsage && usage.PromptTokens != 4 {
				t.Fatalf("usage lost on parse failure: %+v", usage)
			}
		})
	}
}

func TestLongHTTPErrorBodyIsTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(strings.Repeat("x", 500)))
	}))
	defer srv.Close()
	_, _, err := New(srv.URL, "m", "").Plan(context.Background(), "p")
	if err == nil {
		t.Fatal("expected error")
	}
	if len(err.Error()) > 230 || !strings.HasSuffix(err.Error(), "…") {
		t.Fatalf("error was not truncated: %d bytes %q", len(err.Error()), err)
	}
}

type flakyTransport struct {
	calls atomic.Int32
	base  http.RoundTripper
}

func (f *flakyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if f.calls.Add(1) <= 2 {
		return nil, fmt.Errorf("simulated transport failure")
	}
	return f.base.RoundTrip(r)
}

func TestPlanRetriesTransportFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(openAIContent(`{"actions":[{"kind":"halt","args":{}}]}`, Usage{}))
	}))
	defer srv.Close()
	tpt := &flakyTransport{base: http.DefaultTransport}
	c := New(srv.URL, "m", "")
	c.HTTP = &http.Client{Transport: tpt}
	actions, _, err := c.Plan(context.Background(), "p")
	if err != nil || len(actions) != 1 {
		t.Fatalf("retry failed: %+v %v", actions, err)
	}
	if tpt.calls.Load() != 3 {
		t.Fatalf("expected 3 transport attempts, got %d", tpt.calls.Load())
	}
}

func TestHTTP503IsNotRetried(t *testing.T) {
	// The retry loop wraps only the request construction/Do call; status
	// checking happens after it. A 503 therefore fails on the first attempt.
	// See the bug report for the production consequence.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
		_, _ = w.Write([]byte("try again"))
	}))
	defer srv.Close()
	_, _, err := New(srv.URL, "m", "").Plan(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("expected 503 error, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 attempt for an HTTP error response, got %d", calls.Load())
	}
}

func TestCostCalculation(t *testing.T) {
	cases := []struct {
		name string
		c    *Client
		u    Usage
		want float64
	}{
		{"openai typical", New("http://x", "m", ""), Usage{PromptTokens: 1000, CompletionTokens: 100}, 1000.0/1e6*0.25 + 100.0/1e6*2.0},
		{"openai zero", New("http://x", "m", ""), Usage{}, 0},
		{"anthropic typical", NewAnthropic("http://x", "m", ""), Usage{PromptTokens: 1000, CompletionTokens: 100}, 1000.0/1e6*3.0 + 100.0/1e6*15.0},
		{"custom pricing", func() *Client { c := New("http://x", "m", ""); c.CostPer1MIn, c.CostPer1MOut = 1, 1; return c }(), Usage{PromptTokens: 1e6, CompletionTokens: 1e6}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.c.Cost(c.u)
			if diff := got - c.want; diff > 1e-12 || diff < -1e-12 {
				t.Fatalf("Cost = %v, want %v", got, c.want)
			}
		})
	}
}

func TestStripFencesAndTruncate(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"```json\n{}\n```", "{}"},
		{"```\n{}\n```", "{}"},
		{"  {}  ", "{}"},
		{"{ }", "{ }"},
	} {
		if got := stripFences(c.in); got != c.want {
			t.Fatalf("stripFences(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"abcdefghijk", 5, "abcde…"},
		{"", 2, ""},
	} {
		if got := truncate(c.in, c.n); got != c.want {
			t.Fatalf("truncate(%q,%d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}
