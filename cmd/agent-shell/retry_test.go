package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otsoos/internal/agent"
)

func TestInteractiveRetryKeepsToolResult(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, dir)
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var body struct{ Messages []agent.Message }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch requests {
		case 1:
			message := agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: "read", Type: "function", Function: agent.FunctionCall{Name: "read_file", Arguments: `{"path":"AGENTS.md"}`}}}}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": message}}})

		case 2:
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"message":"RateLimitError: tokens per day"}}`)
		case 3:
			users, tools := 0, 0
			for _, m := range body.Messages {
				if m.Role == "user" {
					users++
				}
				if m.Role == "tool" {
					tools++
					if m.ToolCallID != "read" {
						t.Error("wrong tool result")
					}
				}
			}
			if users != 1 || tools != 1 {
				t.Errorf("retry duplicated history: users=%d tools=%d", users, tools)
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"recovered"}}]}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	t.Setenv("LLM_GATEWAY_URL", server.URL)
	t.Setenv("LLM_GATEWAY_KEY", "test")
	err := runChat(context.Background(), "", "posix", "retry-test", false, defaultWindow, defaultReserve, bufio.NewScanner(strings.NewReader("Read instructions\n/retry\n/exit\n")))
	if err != nil || requests != 3 {
		t.Fatalf("err=%v requests=%d", err, requests)
	}
	session, history, err := openSession("retry-test")
	if err != nil {
		t.Fatal(err)
	}
	defer session.lock.Close()
	if len(history) != 4 || history[3].Content != "recovered" {
		t.Fatalf("incorrect saved history: %+v", history)
	}
}
