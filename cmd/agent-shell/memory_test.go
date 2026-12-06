package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otsoos/internal/agent"
)

func TestSharedFactsAcrossChats(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, dir)
	}
	prompts := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []agent.Message }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) == 0 {
			http.Error(w, "bad request", 400)
			return
		}
		prompts <- body.Messages[len(body.Messages)-1].Content
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer server.Close()
	t.Setenv("LLM_GATEWAY_URL", server.URL)
	t.Setenv("LLM_GATEWAY_KEY", "test")
	change := func(key, forget, value string) {
		t.Helper()
		if _, err := userFacts(key, forget, value); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(chat string) string {
		t.Helper()
		if err := run(context.Background(), "format?", "posix", chat, false); err != nil {
			t.Fatal(err)
		}
		return <-prompts
	}
	change("format", "", "XLSX")
	if !strings.Contains(ask("first"), "XLSX") {
		t.Fatal("missing saved fact")
	}
	change("format", "", "PDF")
	facts, err := userFacts("", "", "")
	if err != nil || len(facts) != 1 || facts[0].Text != "PDF" {
		t.Fatal("incorrect fact list")
	}
	if got := ask("second"); !strings.Contains(got, "PDF") || strings.Contains(got, "XLSX") {
		t.Fatal(got)
	}
	change("", "format", "")
	if got := ask("third"); got != "format?" {
		t.Fatal(got)
	}
	if rankedFacts([]fact{{"a", "English"}, {"b", "PDF report"}}, "report")[0] != "b: PDF report" {
		t.Fatal("incorrect relevance order")
	}
}
