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
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"otsoos/internal/agent"
	"otsoos/internal/mcp"
)

type chatMCPRequest struct {
	Messages []agent.Message
	Tools    []agent.Definition
}

func useMCPTestGateway(t *testing.T, answer func(chatMCPRequest) agent.Message) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request chatMCPRequest
		if r.URL.Path != "/chat/completions" || json.NewDecoder(r.Body).Decode(&request) != nil || len(request.Messages) == 0 {
			http.Error(w, "bad chat request", 400)
			return
		}
		reply := answer(request)
		finish := "stop"
		if len(reply.ToolCalls) > 0 {
			finish = "tool_calls"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": finish, "message": reply}}})
	}))
	t.Cleanup(server.Close)
	t.Setenv("LLM_GATEWAY_URL", server.URL)
	t.Setenv("LLM_GATEWAY_KEY", "local-test")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
}

func mcpAssistantCall(id, name, arguments string) agent.Message {
	return agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{{
		ID: id, Type: "function", Function: agent.FunctionCall{Name: name, Arguments: arguments},
	}}}
}

func TestMCPChatRoundTrip(t *testing.T) {
	const name = "mcp_demo-b__get_challenge"
	var results atomic.Int32
	useMCPTestGateway(t, func(req chatMCPRequest) agent.Message {
		var found bool
		for _, tool := range req.Tools {
			if tool.Function.Name == name {
				found = true
				if tool.Function.Description != "Generate digits" || !bytes.Contains(tool.Function.Parameters, []byte("\"length\"")) {
					t.Errorf("tool definition %+v", tool)
				}
			}
		}
		if !found {
			t.Error("missing selected tool")
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "user" {
			switch last.Content {
			case "eight digits":
				return mcpAssistantCall("probe-ok", name, "{\"length\":8}")
			case "zero digits":
				return mcpAssistantCall("probe-error", name, "{\"length\":0}")
			}
		}
		if last.Role == "tool" {
			results.Add(1)
			var payload struct{ Status, Data, Error string }
			err := json.Unmarshal([]byte(last.Content), &payload)
			switch last.ToolCallID {
			case "probe-ok":
				if err != nil || payload.Status != "ok" || payload.Data != "07319045" {
					t.Errorf("success: %+v, %v", payload, err)
				}
			case "probe-error":
				if err != nil || payload.Status != "error" || !strings.Contains(payload.Error, "от 1 до 64") {
					t.Errorf("failure: %+v, %v", payload, err)
				}
			default:
				t.Errorf("unexpected tool call ID: %q", last.ToolCallID)
			}
		}
		return agent.Message{Role: "assistant", Content: "verified"}
	})
	config := writeMCPChatConfig(t, mcpConfigJSON("demo-a", "demo-b"))
	log, err := os.Create(filepath.Join(t.TempDir(), "stderr.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	prev := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = prev }()

	var started []string
	opts := mcpChatOptions{configPath: &config, stderr: log, exchange: func(_ context.Context, server mcp.Server, _ io.Writer, call func(io.Reader, io.Writer) error) error {
		started = append(started, server.ID)
		var reply string
		switch len(started) {
		case 1, 2:
			reply = mcpChatList
		case 3:
			reply = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"07319045\"}]}}\n"
		case 4:
			reply = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"Длина должна быть целым числом от 1 до 64\"}],\"isError\":true}}\n"
		default:
			return errors.New("unexpected invocation")
		}
		var wire bytes.Buffer
		err := call(strings.NewReader(mcpChatInitialize+reply), &wire)
		if len(started) > 2 {
			length := "8"
			if len(started) == 4 {
				length = "0"
			}
			if server.ID != "demo-b" || !strings.Contains(wire.String(), "\"name\":\"get_challenge\"") ||
				!strings.Contains(wire.String(), "\"length\":"+length) || strings.Contains(wire.String(), "\"tools/list\"") {
				t.Errorf("routed to %s: %s", server.ID, &wire)
			}
		}
		return err
	}}
	input := bufio.NewScanner(strings.NewReader("zero digits\nordinary question\n/exit\n"))
	if err := runChatWithMCP(context.Background(), "eight digits", "posix", "", false, defaultWindow, defaultReserve, input, opts); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	if results.Load() != 2 || !reflect.DeepEqual(started, []string{"demo-a", "demo-b", "demo-b", "demo-b"}) ||
		strings.Count(string(content), "◌ "+name) != 2 {
		t.Fatalf("started %v, results %d, terminal %s", started, results.Load(), content)
	}
}

func TestMCPChatFallback(t *testing.T) {
	var requests atomic.Int32
	useMCPTestGateway(t, func(req chatMCPRequest) agent.Message {
		requests.Add(1)
		foundShell := false
		for _, tool := range req.Tools {
			if strings.HasPrefix(tool.Function.Name, "mcp_") {
				t.Errorf("unexpected MCP function %s", tool.Function.Name)
			}
			foundShell = foundShell || tool.Function.Name == "shell"
		}
		if !foundShell {
			t.Error("missing shell")
		}
		return agent.Message{Role: "assistant", Content: "ordinary answer"}
	})
	config := writeMCPChatConfig(t, mcpConfigJSON("missing"))
	var diagnostics bytes.Buffer
	opts := mcpChatOptions{configPath: &config, stderr: &diagnostics, exchange: func(context.Context, mcp.Server, io.Writer, func(io.Reader, io.Writer) error) error {
		return errors.New("image missing")
	}}
	if err := runChatWithMCP(context.Background(), "ordinary question", "posix", "", false, defaultWindow, defaultReserve, nil, opts); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 || !strings.Contains(diagnostics.String(), "[missing]") || !strings.Contains(diagnostics.String(), "Предупреждение") {
		t.Fatalf("requests %d, diagnostics %s", requests.Load(), &diagnostics)
	}
}

type mcpTestWriter func([]byte) (int, error)

func (w mcpTestWriter) Write(p []byte) (int, error) { return w(p) }

func TestMCPChatDockerIntegration(t *testing.T) {
	if os.Getenv("MCP_DOCKER_INTEGRATION") != "1" {
		t.Skip("requires Docker and the built MCP images")
	}
	docker, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	const timeTool = "mcp_time__get_current_time"
	const timeConfig = "{\"id\":\"time\",\"image\":\"otsoos/mcp-time:local\",\"command\":[\"/app/.venv/bin/mcp-server-time\",\"--local-timezone\",\"UTC\"]}"
	const demoConfig = "{\"id\":\"demo-a\",\"image\":\"otsoos/mcp-demo:local\",\"command\":[\"/usr/local/bin/mcp-demo\",\"serve\"]}"
	idLine := regexp.MustCompile("^Контейнер MCP \\[[a-z0-9-]+\\] ([0-9a-f]{64})\\n$")
	for _, cancelCall := range []bool{false, true} {
		name := "time"
		servers := demoConfig + "," + timeConfig
		wantSessions := []string{"demo-a", "time", "time"}
		if cancelCall {
			name = "cancel"
			servers = timeConfig
			wantSessions = []string{"time", "time"}
		}
		t.Run(name, func(t *testing.T) {
			var received atomic.Bool
			useMCPTestGateway(t, func(req chatMCPRequest) agent.Message {
				last := req.Messages[len(req.Messages)-1]
				if last.Role == "user" {
					return mcpAssistantCall("time-1", timeTool, "{\"timezone\":\"Europe/Moscow\"}")
				}
				var payload struct{ Status, Data string }
				var result struct{ Timezone, Datetime string }
				if last.Role != "tool" || last.ToolCallID != "time-1" || json.Unmarshal([]byte(last.Content), &payload) != nil ||
					payload.Status != "ok" || json.Unmarshal([]byte(payload.Data), &result) != nil || result.Timezone != "Europe/Moscow" {
					t.Errorf("unexpected MCP tool result: %+v", last)
				}
				got, err := time.Parse(time.RFC3339, result.Datetime)
				if err != nil || time.Since(got) > 15*time.Second || time.Until(got) > 3*time.Second {
					t.Errorf("invalid current time %q, %v", result.Datetime, err)
				}
				received.Store(true)
				return agent.Message{Role: "assistant", Content: "verified Moscow time"}
			})
			cfg := writeMCPChatConfig(t, []byte("{\"servers\":["+servers+"]}"))
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			var ids, names []string
			var diagnostics bytes.Buffer
			log := mcpTestWriter(func(p []byte) (int, error) {
				if match := idLine.FindSubmatch(p); match != nil {
					id := string(match[1])
					ids = append(ids, id)
					t.Cleanup(func() {
						ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
						defer stop()
						_, _ = docker.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
					})
				}
				return diagnostics.Write(p)
			})
			options := mcpChatOptions{configPath: &cfg, stderr: log, exchange: func(ctx context.Context, server mcp.Server, stderr io.Writer, run func(io.Reader, io.Writer) error) error {
				names = append(names, server.ID)
				if len(names) != len(wantSessions) {
					return mcp.RunDocker(ctx, server, stderr, run)
				}
				return mcp.RunDocker(ctx, server, stderr, func(r io.Reader, w io.Writer) error {
					if len(ids) != len(names) {
						return errors.New("missing container ID before exchange")
					}
					check, err := docker.ContainerInspect(ctx, ids[len(ids)-1], client.ContainerInspectOptions{})
					if err != nil {
						return err
					}
					host := check.Container.HostConfig
					if host == nil || host.NetworkMode != "none" || !host.ReadonlyRootfs || host.Tmpfs["/workspace"] == "" ||
						host.Tmpfs["/tmp"] == "" || len(host.Binds) != 0 || len(host.Mounts) != 0 ||
						check.Container.Config == nil || check.Container.Config.User != "10001:10001" {
						t.Error("MCP session did not use the isolated profile")
					}
					if cancelCall {
						original := w
						w = mcpTestWriter(func(p []byte) (int, error) {
							n, err := original.Write(p)
							if err == nil && n == len(p) {
								cancel()
							}
							return n, err
						})
					}
					return run(r, w)
				})
			}}
			err := runChatWithMCP(ctx, "Time in Moscow", "posix", "", false, defaultWindow, defaultReserve, nil, options)
			if cancelCall {
				if !errors.Is(err, context.Canceled) || received.Load() {
					t.Errorf("cancel returned %v, result was delivered: %t", err, received.Load())
				}
			} else if err != nil || !received.Load() {
				t.Errorf("Time returned %v, result was delivered: %t", err, received.Load())
			}
			if !reflect.DeepEqual(names, wantSessions) || len(ids) != len(wantSessions) {
				t.Fatalf("sessions %v, containers %v, diagnostics %s", names, ids, &diagnostics)
			}
			for _, id := range ids {
				check, stop := context.WithTimeout(context.Background(), 5*time.Second)
				_, err := docker.ContainerInspect(check, id, client.ContainerInspectOptions{})
				stop()
				if !errdefs.IsNotFound(err) {
					t.Errorf("container %s still present or inspect failed: %v", id, err)
				}
			}
		})
	}
}
