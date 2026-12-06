package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"otsoos/internal/agent"
)

func TestAgentShellTracesModelRequest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	traceHeaders := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/traces" {
			w.Header().Set("Content-Type", "application/x-protobuf")
			return
		}
		traceHeaders <- r.Header.Get("Traceparent")
		w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer server.Close()
	t.Setenv("LLM_GATEWAY_URL", server.URL)
	t.Setenv("LLM_GATEWAY_KEY", "fixture-key")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", server.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	if err := run(t.Context(), "test prompt", "posix", "", false); err != nil {
		t.Fatal(err)
	}
	select {
	case parent := <-traceHeaders:
		if !strings.HasPrefix(parent, "00-") || !strings.HasSuffix(parent, "-01") {
			t.Fatalf("expected a sampled W3C trace header, got %q", parent)
		}
	default:
		t.Fatal("model request was not sent")
	}
}

func TestConsoleTelemetryModeHidesRawFailure(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	stderr := os.Stderr
	t.Cleanup(func() { os.Stderr = stderr })
	os.Stderr = writer
	ui := &consoleUI{metadataOnly: true}
	ui.failure(errors.New("upstream-private-payload-marker"))
	_ = writer.Close()
	os.Stderr = stderr
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "upstream-private-payload-marker") || len(data) == 0 {
		t.Fatalf("expected a safe diagnostic, got %q", data)
	}
}

// Run with SANDBOX_INTEGRATION=1 and alpine:3.22 available to Docker.
func TestShellRoundTrip(t *testing.T) {
	if os.Getenv("SANDBOX_INTEGRATION") != "1" {
		t.Skip("requires Docker")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []agent.Message
			Tools    []agent.Definition
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "invalid request", 400)
			return
		}
		hasShell := false
		for _, tool := range req.Tools {
			name := tool.Function.Name
			hasShell = hasShell || name == "shell"
			if strings.HasPrefix(name, "mcp_") {
				http.Error(w, "unexpected MCP tool", 400)
				return
			}
		}
		if !hasShell {
			http.Error(w, "invalid request", 400)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "user" {
			w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"probe","type":"function","function":{"name":"shell","arguments":"{\"command\":\"pwd; exit 7\"}"}}]}}]}`))
			return
		}
		var payload struct{ Status, Data string }
		var result struct {
			Stdout   string
			ExitCode int `json:"exit_code"`
		}
		if last.Role != "tool" || last.ToolCallID != "probe" || json.Unmarshal([]byte(last.Content), &payload) != nil || payload.Status != "ok" || json.Unmarshal([]byte(payload.Data), &result) != nil || result.Stdout != "/workspace\n" || result.ExitCode != 7 {
			http.Error(w, "wrong shell result", 400)
			return
		}
		w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"verified"}}]}`))
	}))
	defer server.Close()
	t.Setenv("LLM_GATEWAY_KEY", "local-test")
	t.Setenv("LLM_GATEWAY_URL", server.URL)
	if err := run(context.Background(), "check workspace", "posix", "", false); err != nil {
		t.Fatal(err)
	}
}

func TestSessionResumesAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	requests := make(chan []agent.Message, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []agent.Message }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		requests <- body.Messages
		w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"saved"}}]}`))
	}))
	defer server.Close()
	t.Setenv("LLM_GATEWAY_URL", server.URL)
	t.Setenv("LLM_GATEWAY_KEY", "local-test")
	for _, prompt := range []string{"first", "second"} {
		if err := run(context.Background(), prompt, "posix", "demo", false); err != nil {
			t.Fatal(err)
		}
	}
	<-requests
	history := <-requests
	if len(history) != 4 || history[0].Role != "system" || history[1].Content != "first" || history[2].Content != "saved" || history[3].Content != "second" {
		t.Fatalf("unexpected resumed history: %+v", history)
	}
}
