package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otsoos/internal/agent"
)

func TestHistorySearchFindsLateExcerpt(t *testing.T) {
	original := strings.Repeat("ранняя строка ", 150) + "контрольный номер Ш-1937"
	tool := historySearch{archive: []agent.Message{{Role: "user", Content: "обсуждаем номер"}, {Role: "tool", Content: original}}}
	response, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"контрольный номер"}`))
	if err != nil {
		t.Fatal(err)
	}
	var hits []historyHit
	if err := json.Unmarshal([]byte(response), &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0].Message != 2 || hits[0].Role != "tool" || !strings.Contains(hits[0].Excerpt, "Ш-1937") || !strings.Contains(original, hits[0].Excerpt) {
		t.Fatalf("incorrect excerpt: %s", response)
	}
	response, err = tool.Execute(context.Background(), json.RawMessage(`{"query":"несуществующий"}`))
	if err != nil || response != "[]" {
		t.Fatalf("unexpected result: %s %v", response, err)
	}
}
