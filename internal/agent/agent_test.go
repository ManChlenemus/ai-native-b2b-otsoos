package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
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
