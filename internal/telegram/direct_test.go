package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otsoos/internal/agent"
	"otsoos/internal/cli"
	"otsoos/internal/gateway"
)

func TestDirectConversationPersists(t *testing.T) {
	var seen [][]agent.Message
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []agent.Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		seen = append(seen, body.Messages)
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Привет"}}]}`))
	}))
	defer server.Close()
	dir := t.TempDir()
	backend := &DirectBackend{Dir: dir, Model: &gateway.Client{BaseURL: server.URL, APIKey: "test", Model: "assistant"}}
	output := cli.ReplyOutput{Text: func(s string) error {
		if s != "Привет" {
			t.Error(s)
		}
		return nil
	}}
	id, err := backend.SendTurn(context.Background(), "", "Первое", output)
	if err != nil {
		t.Fatal(err)
	}
	backend = &DirectBackend{Dir: dir, Model: &gateway.Client{BaseURL: server.URL, APIKey: "test", Model: "assistant"}}
	if _, err := backend.SendTurn(context.Background(), id, "Второе", output); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || len(seen[1]) != 4 || seen[1][1].Content != "Первое" || seen[1][2].Content != "Привет" || !strings.Contains(seen[1][3].Content, "Второе") {
		t.Fatalf("history=%v", seen)
	}
}
