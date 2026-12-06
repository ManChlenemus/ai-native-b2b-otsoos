package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/gateway"
)

func TestLiveLongContext(t *testing.T) {
	if os.Getenv("AGENT_LIVE_CONTEXT") != "1" {
		t.Skip("requires live gateway")
	}
	t.Chdir("../..")
	c, err := loadConnections()
	if err != nil {
		t.Fatal(err)
	}
	model := &gateway.Client{BaseURL: c.gatewayURL, APIKey: c.gatewayKey, Model: "assistant", MaxCompletionTokens: 1800}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	history := []agent.Message{{Role: "system", Content: "Answer using the conversation notes and current request."}}
	for i := 0; i < 8; i++ {
		requirement := "Format CSV, deadline Monday."
		if i >= 4 {
			requirement = "Correction: format XLSX, deadline Friday. Previous CSV/Monday requirements are superseded."
		}
		history = append(history, agent.Message{Role: "user", Content: requirement + " Reference identifier is KITE-628. " + strings.Repeat("Incidental background on report layout. ", 18)}, agent.Message{Role: "assistant", Content: "Requirements recorded. Report remains unfinished."})
	}
	history = append(history, agent.Message{Role: "user", Content: "Use the latest requirements. Report the format, deadline, identifier and whether work is finished."})
	w := contextWindow{budget: 4200, model: model}
	out, err := w.build(ctx, history, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if w.covered < 3 {
		t.Fatal("no compaction")
	}
	for i := 0; i < 7; i++ {
		id := fmt.Sprint(i)
		history = append(history, agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: id, Type: "function", Function: agent.FunctionCall{Name: "shell", Arguments: `{"command":"cat log"}`}}}}, agent.Message{Role: "tool", ToolCallID: id, Content: "Observed: file exists; report unfinished. " + strings.Repeat("diagnostic line ", 80)})
	}
	out, err = w.build(ctx, history, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if estimate(out, nil) > 4200 || len(out[len(out)-2].ToolCalls) != 1 || out[len(out)-1].ToolCallID != "6" {
		t.Fatal("invalid current tool round")
	}
	out = append(out, agent.Message{Role: "user", Content: "Reply only with the latest format, deadline, identifier, and finished or unfinished."})
	reply, err := model.Complete(ctx, out, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ToLower(reply.Content)
	for _, value := range []string{"xlsx", "friday", "kite-628", "unfinished"} {
		if !strings.Contains(text, value) {
			t.Fatalf("missing %s: %s", value, reply.Content)
		}
	}
	t.Logf("Covered=%d; estimate=%d; answer=%s", w.covered, estimate(out, nil), reply.Content)
}
