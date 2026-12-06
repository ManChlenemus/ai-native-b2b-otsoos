package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

func TestConfiguredDockerIntegration(t *testing.T) {
	if os.Getenv("MCP_DOCKER_INTEGRATION") != "1" {
		t.Skip("requires Docker and the otsoos/mcp-demo:local image")
	}
	docker, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docker.Close() })

	missingImage := fmt.Sprintf("otsoos/mcp-config-missing:%d", time.Now().UnixNano())
	inspectCtx, stopInspect := context.WithTimeout(context.Background(), 10*time.Second)
	_, err = docker.ImageInspect(inspectCtx, missingImage)
	stopInspect()
	if !errdefs.IsNotFound(err) {
		t.Fatalf("cannot establish missing image: %v", err)
	}

	server := func(id, image string, args ...string) map[string]any {
		return map[string]any{"id": id, "image": image, "command": args}
	}
	absent := server("missing", missingImage, "/usr/local/bin/mcp-demo", "serve")
	demoA := server("demo-a", dockerDemoImage, "/usr/local/bin/mcp-demo", "serve")
	demoB := server("demo-b", dockerDemoImage, "/usr/local/bin/mcp-demo", "serve")
	slow := server("slow", dockerDemoImage, "/bin/sh", "-c", "sleep 6; exec /usr/local/bin/mcp-demo serve")
	hang := server("hang", dockerDemoImage, "/bin/sh", "-c", "exec sleep 60")

	for _, tt := range []struct {
		name, operation, arguments, target, stdout, diagnostic string
		servers                                                []map[string]any
		containers                                             int
		wantError, cancelExchange                              bool
	}{
		{"call after missing image", "call", "{\"length\":8}", "mcp_demo-b__get_challenge", "^[0-9]{8}\n$", "[missing]", []map[string]any{absent, demoA, demoB}, 2, false, false},
		{"list after missing image", "list", "", "", "^mcp_demo-a__get_challenge\nmcp_demo-b__get_challenge\n$", "[missing]", []map[string]any{absent, demoA, demoB}, 2, false, false},
		{"tool error", "call", "{\"length\":0}", "mcp_demo-b__get_challenge", "^$", "\"isError\":true", []map[string]any{demoA, demoB}, 2, true, false},
		{"slow initialize", "list", "", "", "^mcp_slow__get_challenge\n$", "[slow]", []map[string]any{slow}, 1, false, false},
		{"only missing image", "list", "", "", "^$", "[missing]", []map[string]any{absent}, 0, true, false},
		{"cancel exchange", "list", "", "", "^$", "[hang]", []map[string]any{hang, demoB}, 1, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := filepath.Join(t.TempDir(), "mcp.json")
			data, err := json.Marshal(map[string]any{"servers": tt.servers})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config, data, 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{tt.operation, "--config", config, "--trace"}
			if tt.target != "" {
				args = append(args, "--args", tt.arguments, tt.target)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			cleanup := newDockerTestLog(t, docker)
			var ids []string
			var diagnostics, output bytes.Buffer
			ready := false
			stderr := dockerTestWriter(func(data []byte) (int, error) {
				line := string(data)
				if strings.HasPrefix(line, "Контейнер MCP [") {
					fields := strings.Fields(line)
					if len(fields) == 4 {
						id := fields[3]
						ids = append(ids, id)
						cleanup.onCreate(id)
					}
				}
				if tt.cancelExchange && !ready && len(ids) == 1 && strings.Contains(line, "[hang] client -> server") {
					ready = true
					checkDockerIsolation(t, docker, ids[0], dockerDemoImage)
					cancel()
				}
				return diagnostics.Write(data)
			})
			stdout := dockerTestWriter(func(data []byte) (int, error) {
				for _, id := range ids {
					assertDockerContainerRemoved(t, docker, id)
				}
				return output.Write(data)
			})

			err = run(ctx, args, strings.NewReader(""), stdout, stderr)
			if (err != nil) != tt.wantError || len(ids) != tt.containers ||
				!regexp.MustCompile(tt.stdout).MatchString(output.String()) ||
				!strings.Contains(diagnostics.String(), tt.diagnostic) {
				t.Fatalf("stdout %q, stderr %q, containers %v, error %v", &output, &diagnostics, ids, err)
			}
			if tt.cancelExchange && (!ready || !errors.Is(err, context.Canceled)) {
				t.Fatalf("exchange ready %t, error %v", ready, err)
			}
			if tt.target != "" && (strings.Count(diagnostics.String(), "\"method\":\"tools/call\"") != 1 ||
				!strings.Contains(diagnostics.String(), "\"name\":\"get_challenge\"")) {
				t.Fatalf("unexpected call trace: %s", &diagnostics)
			}
			for _, id := range ids {
				assertDockerContainerRemoved(t, docker, id)
			}
		})
	}
}
