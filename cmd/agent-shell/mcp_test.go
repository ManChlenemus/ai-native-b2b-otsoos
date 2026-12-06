package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"otsoos/internal/agent"
	"otsoos/internal/mcp"
	"otsoos/internal/mcpdemo"
)

const mcpChatInitialize = "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{\"tools\":{}},\"serverInfo\":{\"name\":\"test\",\"version\":\"1\"}}}\n"
const mcpChatDefinition = "{\"name\":\"get_challenge\",\"description\":\"Generate digits\",\"inputSchema\":{\"type\":\"object\",\"properties\":{\"length\":{\"type\":\"integer\"}}}}"
const mcpChatList = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[" + mcpChatDefinition + "]}}\n"

func mcpConfigJSON(ids ...string) []byte {
	servers := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		servers = append(servers, map[string]any{"id": id, "image": "local:mcp", "command": []string{"/bin/mcp"}})
	}
	raw, _ := json.Marshal(map[string]any{"servers": servers})
	return raw
}

func writeMCPChatConfig(t *testing.T, raw []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestLoadMCPCatalog(t *testing.T) {
	pathEmpty := ""
	pathMissing := filepath.Join(t.TempDir(), "missing.json")
	pathMalformed := writeMCPChatConfig(t, []byte("{"))
	pathDuplicate := writeMCPChatConfig(t, mcpConfigJSON("same", "same"))
	started := 0
	var log bytes.Buffer
	options := mcpChatOptions{stderr: &log, exchange: func(_ context.Context, server mcp.Server, _ io.Writer, exchange func(io.Reader, io.Writer) error) error {
		started++
		if server.ID == "down" {
			return errors.New("Docker unavailable")
		}
		return exchange(strings.NewReader(mcpChatInitialize+mcpChatList), io.Discard)
	}}
	if entries, err := loadMCPCatalog(context.Background(), options); len(entries) != 0 || err != nil || started != 0 {
		t.Fatalf("no flag: %+v, %v, calls %d", entries, err, started)
	}
	for _, file := range []*string{&pathEmpty, &pathMissing, &pathMalformed, &pathDuplicate} {
		options.configPath = file
		if _, err := loadMCPCatalog(context.Background(), options); err == nil || started != 0 {
			t.Fatalf("invalid path %q: %v, calls %d", *file, err, started)
		}
	}
	partial := writeMCPChatConfig(t, mcpConfigJSON("down", "good"))
	options.configPath = &partial
	entries, err := loadMCPCatalog(context.Background(), options)
	if err != nil || len(entries) != 1 || entries[0].Name() != "mcp_good__get_challenge" || !strings.Contains(log.String(), "[down]") {
		t.Fatalf("partial: %+v, %v, %q", entries, err, &log)
	}
	down := writeMCPChatConfig(t, mcpConfigJSON("down"))
	options.configPath = &down
	log.Reset()
	if entries, err := loadMCPCatalog(context.Background(), options); len(entries) != 0 || err != nil || !strings.Contains(log.String(), "Предупреждение") {
		t.Fatalf("all down: %+v, %v, %q", entries, err, &log)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := loadMCPCatalog(ctx, options); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

type namedChatTestTool string

func (tool namedChatTestTool) Definition() agent.Definition {
	return agent.Definition{Function: agent.FunctionDefinition{Name: string(tool)}}
}
func (tool namedChatTestTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", nil
}

func TestRegisterMCPTools(t *testing.T) {
	var tool mcpdemo.ToolDefinition
	if err := json.Unmarshal([]byte(mcpChatDefinition), &tool); err != nil {
		t.Fatal(err)
	}
	a := mcp.Entry{Server: mcp.Server{ID: "demo-a"}, Tool: tool}
	b := mcp.Entry{Server: mcp.Server{ID: "demo-b"}, Tool: tool}
	badName := mcp.Entry{Server: mcp.Server{ID: "dot"}, Tool: mcpdemo.ToolDefinition{Name: "bad.name", InputSchema: tool.InputSchema}}
	longName := mcp.Entry{Server: mcp.Server{ID: "long"}, Tool: mcpdemo.ToolDefinition{Name: strings.Repeat("a", 64), InputSchema: tool.InputSchema}}
	badSchema := mcp.Entry{Server: mcp.Server{ID: "invalid"}, Tool: mcpdemo.ToolDefinition{Name: "schema", InputSchema: json.RawMessage("{\"type\":\"array\"}")}}
	conflict := mcp.Entry{Server: mcp.Server{ID: "conflict"}, Tool: tool}
	var log bytes.Buffer
	tools := registerMCPTools([]mcp.Entry{a, b, badName, longName, badSchema, conflict}, []agent.Tool{namedChatTestTool(conflict.Name())}, mcpChatOptions{stderr: &log})
	if len(tools) != 2 {
		t.Fatalf("registered %d tools, diagnostics %s", len(tools), &log)
	}
	for i, want := range []string{"mcp_demo-a__get_challenge", "mcp_demo-b__get_challenge"} {
		def := tools[i].Definition()
		if def.Type != "function" || def.Function.Name != want || def.Function.Description != tool.Description || !bytes.Equal(def.Function.Parameters, tool.InputSchema) {
			t.Fatalf("definition %+v", def)
		}
	}
	for _, entry := range []mcp.Entry{badName, longName, badSchema, conflict} {
		if !strings.Contains(log.String(), entry.Name()) {
			t.Errorf("missing diagnostic for %s: %q", entry.Name(), &log)
		}
	}
}

func TestMCPChatCatalogLifetime(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	initial := writeMCPChatConfig(t, mcpConfigJSON("first"))
	var requests atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Tools []agent.Definition }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		var names []string
		for _, tool := range request.Tools {
			if strings.HasPrefix(tool.Function.Name, "mcp_") {
				names = append(names, tool.Function.Name)
			}
		}
		n := requests.Add(1)
		expected := "mcp_first__get_challenge"
		if n == 4 {
			expected = "mcp_second__get_challenge"
		}
		if !reflect.DeepEqual(names, []string{expected}) {
			t.Errorf("request %d MCP tools %v", n, names)
		}
		if n == 1 {
			if err := os.WriteFile(initial, mcpConfigJSON("second"), 0600); err != nil {
				t.Error(err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, "{\"choices\":[{\"finish_reason\":\"stop\",\"message\":{\"role\":\"assistant\",\"content\":\"verified\"}}]}")
	}))
	defer api.Close()
	t.Setenv("LLM_GATEWAY_URL", api.URL)
	t.Setenv("LLM_GATEWAY_KEY", "local-test")
	var contacted []string
	opts := mcpChatOptions{configPath: &initial, stderr: io.Discard, exchange: func(_ context.Context, server mcp.Server, _ io.Writer, run func(io.Reader, io.Writer) error) error {
		contacted = append(contacted, server.ID)
		return run(strings.NewReader(mcpChatInitialize+mcpChatList), io.Discard)
	}}
	scanner := bufio.NewScanner(strings.NewReader("second turn\n/new after\nthird turn\n/exit\n"))
	if err := runChatWithMCP(context.Background(), "first turn", "posix", "before", false, defaultWindow, defaultReserve, scanner, opts); err != nil {
		t.Fatal(err)
	}
	if err := runChatWithMCP(context.Background(), "after restart", "posix", "", false, defaultWindow, defaultReserve, nil, opts); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(contacted, []string{"first", "second"}) || requests.Load() != 4 {
		t.Fatalf("contacted %v, requests %d", contacted, requests.Load())
	}
	invalid := writeMCPChatConfig(t, []byte("{}"))
	opts.configPath = &invalid
	if err := runChatWithMCP(context.Background(), "invalid", "posix", "", false, defaultWindow, defaultReserve, nil, opts); err == nil || requests.Load() != 4 || len(contacted) != 2 {
		t.Fatalf("invalid config: %v, requests %d, contacted %v", err, requests.Load(), contacted)
	}
}
