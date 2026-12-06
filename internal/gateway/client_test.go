package gateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otsoos/internal/agent"
	"otsoos/internal/gateway"
)

type testTool struct{ calls int }

func (t *testTool) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name: "echo", Description: "Return supplied text",
		Parameters: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`),
	}}
}

func (t *testTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	t.calls++
	var input struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	if input.Text == "fail" {
		return "", fmt.Errorf("tool failed")
	}
	return input.Text, nil
}

func TestAgentThroughGateway(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args, expected string
		executions                 int
	}{
		{"success", "echo", `{"text":"hello"}`, `"data":"hello"`, 1},
		{"unknown tool", "missing", `{}`, `unknown tool`, 0},
		{"empty arguments", "echo", "", `"status":"ok"`, 1},
		{"invalid arguments", "echo", `{`, `invalid JSON`, 0},
		{"execution error", "echo", `{"text":"fail"}`, `tool failed`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("missing gateway key")
				}
				var input struct {
					Model    string             `json:"model"`
					Messages []agent.Message    `json:"messages"`
					Tools    []agent.Definition `json:"tools"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					http.Error(w, "bad request", 400)
					return
				}
				if input.Model != "assistant" || len(input.Tools) != 1 {
					t.Error("missing model route or tools")
				}
				w.Header().Set("Content-Type", "application/json")
				if requests == 1 {
					call := agent.ToolCall{ID: "call-1", Type: "function", Function: agent.FunctionCall{Name: tc.tool, Arguments: tc.args}}
					message := agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{call}}
					_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message, "finish_reason": "tool_calls"}}})
					return
				}
				if len(input.Messages) != 3 {
					t.Errorf("history length: %d", len(input.Messages))
					http.Error(w, "bad history", 400)
					return
				}
				result := input.Messages[2]
				if len(input.Messages[1].ToolCalls) != 1 || result.Role != "tool" || result.ToolCallID != "call-1" || !strings.Contains(result.Content, tc.expected) {
					t.Errorf("incorrect tool history: %+v", input.Messages)
				}
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
			}))
			defer server.Close()
			tool := &testTool{}
			a := agent.Agent{Model: &gateway.Client{BaseURL: server.URL + "/v1", APIKey: "test-key", Model: "assistant"}, Tools: []agent.Tool{tool}}
			history, err := a.Run(context.Background(), []agent.Message{{Role: "user", Content: "test"}})
			if err != nil {
				t.Fatal(err)
			}
			if requests != 2 || tool.calls != tc.executions || history[len(history)-1].Content != "done" {
				t.Fatalf("unexpected result: requests=%d executions=%d history=%+v", requests, tool.calls, history)
			}
		})
	}
}

func TestGatewayRejectsFailedResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"HTTP error", 429, `rate limit`},
		{"invalid JSON", 200, `{`},
		{"no choices", 200, `{"choices":[]}`},
		{"truncated response", 200, `{"choices":[{"message":{"role":"assistant","content":"partial"},"finish_reason":"length"}]}`},
		{"empty response", 200, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`},
		{"wrong role", 200, `{"choices":[{"message":{"role":"user","content":"text"},"finish_reason":"stop"}]}`},
		{"missing tool calls", 200, `{"choices":[{"message":{"role":"assistant"},"finish_reason":"tool_calls"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) }))
			defer server.Close()
			client := gateway.Client{BaseURL: server.URL, Model: "assistant"}
			if _, err := client.Complete(context.Background(), nil, nil); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
