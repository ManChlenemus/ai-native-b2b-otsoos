package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"otsoos/internal/observability"
)

type modelFunc func(context.Context, []Message, []Definition) (Message, error)

func (f modelFunc) Complete(ctx context.Context, history []Message, definitions []Definition) (Message, error) {
	return f(ctx, history, definitions)
}

type recordingTool struct{ inputs []string }

func (*recordingTool) Definition() Definition {
	return Definition{Type: "function", Function: FunctionDefinition{
		Name: "record", Parameters: json.RawMessage(`{"type":"object"}`),
	}}
}

func (t *recordingTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	t.inputs = append(t.inputs, string(args))
	return "recorded", nil
}

func TestMultipleToolCallsPreserveOrderAndIDs(t *testing.T) {
	tool := &recordingTool{}
	requests := 0
	model := modelFunc(func(ctx context.Context, history []Message, definitions []Definition) (Message, error) {
		requests++
		if requests == 1 {
			return Message{Role: "assistant", ToolCalls: []ToolCall{
				{ID: "one", Type: "function", Function: FunctionCall{Name: "record", Arguments: `{"n":1}`}},
				{ID: "two", Type: "function", Function: FunctionCall{Name: "record", Arguments: `{"n":2}`}},
			}}, nil
		}
		if len(history) != 4 || history[2].ToolCallID != "one" || history[3].ToolCallID != "two" {
			return Message{}, fmt.Errorf("incorrect tool history: %+v", history)
		}
		return Message{Role: "assistant", Content: "done"}, nil
	})
	input := []Message{{Role: "user", Content: "test"}}
	runner := Agent{Model: model, Tools: []Tool{tool}}
	result, err := runner.Run(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 || len(result) != 5 || !reflect.DeepEqual(tool.inputs, []string{`{"n":1}`, `{"n":2}`}) || len(input) != 1 {
		t.Fatalf("unexpected result: requests=%d history=%+v inputs=%v", requests, result, tool.inputs)
	}
}

func TestDuplicateCallIDsDoNotExecuteTools(t *testing.T) {
	tool := &recordingTool{}
	model := modelFunc(func(context.Context, []Message, []Definition) (Message, error) {
		call := ToolCall{ID: "duplicate", Type: "function", Function: FunctionCall{Name: "record", Arguments: "{}"}}
		return Message{Role: "assistant", ToolCalls: []ToolCall{call, call}}, nil
	})
	runner := Agent{Model: model, Tools: []Tool{tool}}
	if _, err := runner.Run(context.Background(), nil); err == nil || len(tool.inputs) != 0 {
		t.Fatal("duplicate IDs must be rejected before executing tools")
	}
}

type loopingModel struct{ calls int }

func (m *loopingModel) Complete(ctx context.Context, history []Message, definitions []Definition) (Message, error) {
	m.calls++
	return Message{Role: "assistant", ToolCalls: []ToolCall{{ID: "call", Type: "function", Function: FunctionCall{Name: "missing", Arguments: `{}`}}}}, nil
}

func TestStepLimit(t *testing.T) {
	model := &loopingModel{}
	a := Agent{Model: model, MaxSteps: 2}
	history, err := a.Run(context.Background(), []Message{{Role: "user", Content: "test"}})
	if err == nil || model.calls != 2 || len(history) != 5 {
		t.Fatalf("expected bounded loop, got calls=%d messages=%d error=%v", model.calls, len(history), err)
	}
}

func TestCancelledRunDoesNotCallModel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	model := &loopingModel{}
	a := Agent{Model: model}
	if _, err := a.Run(ctx, nil); err != context.Canceled || model.calls != 0 {
		t.Fatalf("expected cancellation before model request, got calls=%d error=%v", model.calls, err)
	}
}

type failingTool struct {
	execute func() error
}

func (f failingTool) Definition() Definition { return (&recordingTool{}).Definition() }

func (f failingTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", f.execute()
}

func TestToolOutcomeIsIndependentOfAgentRun(t *testing.T) {
	const private = "tool_private_marker"
	for _, tc := range []struct {
		name, tool, arguments, outcome, code string
		execute, cancel                      bool
		err                                  error
	}{
		{"unknown", private, `{}`, "rejected", "tool_unknown", false, false, nil},
		{"invalid JSON", "record", `{` + private, "rejected", "tool_invalid_arguments", false, false, nil},
		{"execution error", "record", `{}`, "error", "tool_failed", true, false, fmt.Errorf("tool error: %s", private)},
		{"deadline", "record", `{}`, "timeout", "deadline_exceeded", true, false, fmt.Errorf("%s: %w", private, context.DeadlineExceeded)},
		{"cancellation", "record", `{}`, "canceled", "canceled", true, true, fmt.Errorf("%s: %w", private, context.Canceled)},
		{"cancellation with opaque tool error", "record", `{}`, "canceled", "canceled", true, true, fmt.Errorf("tool error: %s", private)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls, executions := 0, 0
			model := modelFunc(func(_ context.Context, history []Message, _ []Definition) (Message, error) {
				calls++
				if calls == 1 {
					return Message{Role: "assistant", ToolCalls: []ToolCall{{ID: private, Type: "function", Function: FunctionCall{Name: tc.tool, Arguments: tc.arguments}}}}, nil
				}
				if len(history) != 2 || !strings.Contains(history[1].Content, `"status":"error"`) {
					t.Errorf("expected tool error in model history: %+v", history)
				}
				return Message{Role: "assistant", Content: "done"}, nil
			})
			tool := failingTool{execute: func() error {
				executions++
				if tc.cancel {
					cancel()
				}
				return tc.err
			}}
			runner := Agent{Model: model, Tools: []Tool{tool}, Recorder: &observability.Recorder{Logger: slog.New(slog.NewJSONHandler(&logs, nil))}}
			_, err := runner.Run(ctx, nil)
			if tc.cancel && err != context.Canceled || !tc.cancel && err != nil || (executions == 1) != tc.execute {
				t.Fatalf("unexpected executions or run outcome: %d, %v", executions, err)
			}
			if strings.Contains(logs.String(), private) {
				t.Fatalf("payload present in telemetry: %s", logs.String())
			}
			decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
			var toolEvent, runEvent map[string]any
			if err := decoder.Decode(&toolEvent); err != nil {
				t.Fatal(err)
			}
			if err := decoder.Decode(&runEvent); err != nil {
				t.Fatal(err)
			}
			if toolEvent["event"] != "tool.call" || toolEvent["outcome"] != tc.outcome || toolEvent["error_code"] != tc.code {
				t.Errorf("unexpected tool event: %v", toolEvent)
			}
			if runEvent["event"] != "agent.run" || (runEvent["outcome"] == "canceled") != tc.cancel || !tc.cancel && runEvent["outcome"] != "ok" {
				t.Errorf("unexpected run event: %v", runEvent)
			}
		})
	}
}
