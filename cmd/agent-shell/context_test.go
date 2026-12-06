package main

import (
	"context"
	"strings"
	"testing"

	"otsoos/internal/agent"
	"otsoos/internal/gateway"
)

type notesModel struct {
	t      *testing.T
	budget int
}

func (m notesModel) Complete(_ context.Context, msg []agent.Message, tools []agent.Definition) (agent.Message, error) {
	if estimate(msg, tools) > m.budget {
		m.t.Fatal("summary input exceeded budget")
	}
	return agent.Message{Role: "assistant", Content: "Original format: CSV. File created."}, nil
}

func TestCompactHistory(t *testing.T) {
	w := contextWindow{budget: 2200, model: notesModel{t, 2200}}
	history := []agent.Message{{Role: "system", Content: "rules"}, {Role: "user", Content: "Use CSV"}, {Role: "assistant", Content: strings.Repeat("done ", 500)}, {Role: "user", Content: "Use XLSX instead"}, {Role: "assistant", ToolCalls: []agent.ToolCall{{ID: "check"}}}, {Role: "tool", ToolCallID: "check", Content: strings.Repeat("output ", 900)}}
	out, err := w.build(context.Background(), history, nil, false)
	if err != nil {
		t.Fatal(err)
	}

	if estimate(out, nil) > w.budget || len(out) != 5 || !strings.Contains(out[1].Content, "File created") || out[2].Content != "Use XLSX instead" || out[3].ToolCalls[0].ID != out[4].ToolCallID || !strings.Contains(out[4].Content, "truncated") || len(history[5].Content) != 6300 {
		t.Fatal("incorrect compacted history")
	}
}

type lengthLimitedModel struct{}

func (lengthLimitedModel) Complete(context.Context, []agent.Message, []agent.Definition) (agent.Message, error) {
	return agent.Message{}, gateway.ErrCompletionLength
}

func TestCompactionContinuesAfterLength(t *testing.T) {
	w := contextWindow{budget: 3000, model: lengthLimitedModel{}}
	history := []agent.Message{{Role: "system", Content: "rules"}, {Role: "user", Content: "Keep the Friday deadline"}, {Role: "assistant", Content: strings.Repeat("Long plan ", 600)}, {Role: "user", Content: "Search the archive"}}
	result, err := w.build(context.Background(), history, nil, false)
	if err != nil || w.covered != 3 || !strings.Contains(w.summary, "Friday") || estimate(result, nil) > w.budget {
		t.Fatalf("incorrect recovery: %+v %v", w, err)
	}
}
