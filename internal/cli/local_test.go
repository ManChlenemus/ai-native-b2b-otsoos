package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"otsoos/internal/agent"
	"otsoos/internal/demotool"
	"otsoos/internal/gateway"
)

type runnerFunc func(context.Context, []agent.Message) ([]agent.Message, error)

func (f runnerFunc) Run(ctx context.Context, history []agent.Message) ([]agent.Message, error) {
	return f(ctx, history)
}

func TestLocalHistoryAfterError(t *testing.T) {
	toolCalls := agent.Message{
		Role: "assistant",
		ToolCalls: []agent.ToolCall{
			{ID: "first", Type: "function"},
			{ID: "second", Type: "function"},
		},
	}
	firstResult := agent.Message{Role: "tool", ToolCallID: "first", Content: "first result"}
	secondResult := agent.Message{Role: "tool", ToolCallID: "second", Content: "second result"}
	for _, tc := range []struct {
		name      string
		returned  []agent.Message
		preserved []agent.Message
	}{
		{name: "no results", returned: []agent.Message{toolCalls}},
		{name: "incomplete", returned: []agent.Message{toolCalls, firstResult}},
		{
			name:      "complete",
			returned:  []agent.Message{toolCalls, firstResult, secondResult},
			preserved: []agent.Message{toolCalls, firstResult, secondResult},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backendErr := errors.New("модель недоступна")
			calls := 0
			send := NewLocal(runnerFunc(func(_ context.Context, history []agent.Message) ([]agent.Message, error) {
				calls++
				switch calls {
				case 1:
					return append(history, agent.Message{Role: "assistant", Content: "первый ответ"}), nil
				case 2:
					return append(history, tc.returned...), backendErr
				case 3:
					want := []agent.Message{
						{Role: "user", Content: "первая реплика"},
						{Role: "assistant", Content: "первый ответ"},
						{Role: "user", Content: "вторая реплика"},
					}
					want = append(want, tc.preserved...)
					want = append(want, agent.Message{Role: "user", Content: "уточнение"})
					if !reflect.DeepEqual(history, want) {
						t.Fatalf("history = %#v, want %#v", history, want)
					}
					return append(history, agent.Message{Role: "assistant", Content: "ответ на уточнение"}), nil
				default:
					t.Fatalf("unexpected call %d", calls)
					return nil, nil
				}
			}))

			var replies []string
			emit := func(text string) error {
				replies = append(replies, text)
				return nil
			}
			ctx := context.Background()
			if err := send(ctx, "первая реплика", emit); err != nil {
				t.Fatal(err)
			}
			if err := send(ctx, "вторая реплика", emit); !errors.Is(err, backendErr) {
				t.Fatalf("err = %v, want %v", err, backendErr)
			}
			if err := send(ctx, "уточнение", emit); err != nil {
				t.Fatal(err)
			}
			if want := []string{"первый ответ", "ответ на уточнение"}; !slices.Equal(replies, want) {
				t.Fatalf("emitted %q, want %q", replies, want)
			}
		})
	}
}

func TestCLIThroughGateway(t *testing.T) {
	var requests atomic.Int32
	challenge := &demotool.Challenge{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestNo := requests.Add(1)
		var input struct {
			Model    string             `json:"model"`
			Messages []agent.Message    `json:"messages"`
			Tools    []agent.Definition `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer test-key" || input.Model != "assistant" {
			t.Errorf("unexpected request to model route %q at %q", input.Model, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch requestNo {
		case 1:
			if len(input.Messages) != 1 || input.Messages[0].Content != "Верни результат инструмента" ||
				len(input.Tools) != 1 || input.Tools[0].Function.Name != "get_challenge" {
				t.Errorf("unexpected first request: %+v", input)
			}
			fmt.Fprintln(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call-1","type":"function","function":{"name":"get_challenge","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		case 2:
			var result struct {
				Status string `json:"status"`
				Data   string `json:"data"`
			}
			if len(input.Messages) != 3 || input.Messages[2].Role != "tool" ||
				input.Messages[2].ToolCallID != "call-1" ||
				json.Unmarshal([]byte(input.Messages[2].Content), &result) != nil ||
				result.Status != "ok" || result.Data == "" {
				t.Errorf("unexpected tool result: %+v", input.Messages)
				http.Error(w, "missing tool result", http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, result.Data)
		default:
			t.Errorf("unexpected request %d", requestNo)
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client := &gateway.Client{BaseURL: server.URL + "/v1", APIKey: "test-key", Model: "assistant"}
	core := &agent.Agent{Model: client, Tools: []agent.Tool{challenge}}
	var out, diagnostics bytes.Buffer
	input := strings.NewReader("Верни результат инструмента\n/exit\n")
	if err := Run(context.Background(), input, &out, &diagnostics, NewLocal(core)); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 || !challenge.MatchesAnswer(strings.TrimSpace(out.String())) ||
		strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("requests = %d, stdout = %q, stderr = %q", requests.Load(), out.String(), diagnostics.String())
	}
}
