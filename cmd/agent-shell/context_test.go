package main

import (
	"context"
	"fmt"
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
	return agent.Message{Role: "assistant", Content: `{"goal":[],"facts":[],"requirements":["CSV"],"completed":["File created"],"pending":[]}`}, nil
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
	if err == nil || w.covered != 1 || w.summary != "" || len(result) != 0 {
		t.Fatalf("invalid summary overwrote history: %+v %v", w, err)
	}
}

func TestManyToolRoundsFitSmallWindow(t *testing.T) {
	history := []agent.Message{{Role: "system", Content: "rules"}, {Role: "user", Content: "Latest requirements: XLSX by Friday"}}
	for i := 0; i < 9; i++ {
		id := fmt.Sprint(i)
		history = append(history, agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: id, Type: "function", Function: agent.FunctionCall{Name: "shell", Arguments: `{"command":"cat log"}`}}}}, agent.Message{Role: "tool", ToolCallID: id, Content: strings.Repeat("observed result ", 90)})
	}
	window := contextWindow{budget: 2200, model: notesModel{t, 2200}}
	out, err := window.build(context.Background(), history, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if estimate(out, nil) > 2200 || out[1].Content != history[1].Content || len(out) != 5 || out[3].ToolCalls[0].ID != "8" || out[4].ToolCallID != "8" {
		t.Fatalf("invalid compacted tool rounds: %+v", out)
	}
	if len(history) != 20 {
		t.Fatal("original history changed")
	}
}

type countedNotes struct {
	notesModel
	calls int
}

func (m *countedNotes) Complete(ctx context.Context, msg []agent.Message, tools []agent.Definition) (agent.Message, error) {
	m.calls++
	return m.notesModel.Complete(ctx, msg, tools)
}

func TestCompactionLeavesHeadroomAndReusesToolNotes(t *testing.T) {
	model := &countedNotes{notesModel: notesModel{t, 5000}}
	window := contextWindow{budget: 5000, model: model}
	history := []agent.Message{{Role: "system", Content: "rules"}}
	for i := 0; i < 12; i++ {
		history = append(history, agent.Message{Role: "user", Content: fmt.Sprintf("Old turn %d. ", i) + strings.Repeat("layout ", 40)}, agent.Message{Role: "assistant", Content: "Recorded"})
	}
	history = append(history, agent.Message{Role: "user", Content: "Latest requirements: XLSX by Friday"})
	for i := 0; i < 5; i++ {
		id := fmt.Sprint(i)
		history = append(history, agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: id, Type: "function", Function: agent.FunctionCall{Name: "web_search", Arguments: `{"query":"weather"}`}}}}, agent.Message{Role: "tool", ToolCallID: id, Content: strings.Repeat("source observation ", 260)})
	}
	out, err := window.build(context.Background(), history, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if window.covered != 25 || estimate(out, nil) > 3500 {
		t.Fatalf("no headroom: covered=%d size=%d", window.covered, estimate(out, nil))
	}
	count := model.calls
	again, err := window.build(context.Background(), history, nil, false)
	if err != nil || model.calls != count || estimate(again, nil) != estimate(out, nil) {
		t.Fatalf("summary rebuilt: before=%d after=%d err=%v", count, model.calls, err)
	}
	if !strings.Contains(fmt.Sprint(again), "XLSX by Friday") || again[len(again)-1].ToolCallID != "4" {
		t.Fatal("lost current request or newest tool exchange")
	}
}
