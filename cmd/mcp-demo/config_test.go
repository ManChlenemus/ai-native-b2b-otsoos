package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadServerConfig(t *testing.T) {
	example := filepath.Join("..", "..", "infra", "mcp-demo", "servers.example.json")
	got, err := loadServerConfig(example)
	want := []configuredServer{
		{ID: "demo-a", Image: "otsoos/mcp-demo:local", Command: []string{"/usr/local/bin/mcp-demo", "serve"}},
		{ID: "demo-b", Image: "otsoos/mcp-demo:local", Command: []string{"/usr/local/bin/mcp-demo", "serve"}},
		{ID: "time", Image: "otsoos/mcp-time:local", Command: []string{"/app/.venv/bin/mcp-server-time", "--local-timezone", "UTC"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("loadServerConfig(example) = %+v, %v", got, err)
	}
	const good = "{\"id\":\"demo-a\",\"image\":\"local:test\",\"command\":[\"/bin/server\",\"\"]}"
	for _, tt := range []struct{ name, body, want string }{
		{"malformed", "{\"servers\":", "JSON"},
		{"trailing document", "{\"servers\":[" + good + "]} {}", "JSON"},
		{"null root", "null", "servers"},
		{"wrong type", "{\"servers\":\"foo\"}", "servers"},
		{"empty servers", "{\"servers\":[]}", "servers"},
		{"empty image", "{\"servers\":[{\"id\":\"a\",\"image\":\" \",\"command\":[\"/bin/server\"]}]}", "image"},
		{"empty command", "{\"servers\":[{\"id\":\"a\",\"image\":\"test\",\"command\":[]}]}", "command"},
		{"null argument", "{\"servers\":[{\"id\":\"a\",\"image\":\"test\",\"command\":[\"/bin/server\",null]}]}", "command"},
		{"relative command", "{\"servers\":[{\"id\":\"a\",\"image\":\"test\",\"command\":[\"bin/server\"]}]}", "command"},
		{"invalid id", "{\"servers\":[" + strings.Replace(good, "demo-a", "Demo_A", 1) + "]}", "id"},
		{"leading hyphen", "{\"servers\":[" + strings.Replace(good, "demo-a", "-time", 1) + "]}", "id"},
		{"repeated id", "{\"servers\":[" + good + "," + good + "]}", "demo-a"},
		{"unknown root field", "{\"servers\":[" + good + "],\"network\":true}", "network"},
		{"unknown entry field", "{\"servers\":[{\"id\":\"a\",\"image\":\"test\",\"command\":[\"/bin/server\"],\"env\":{}}]}", "env"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mcp.json")
			if err := os.WriteFile(path, []byte(tt.body), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := loadServerConfig(path)
			if got != nil || err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("loadServerConfig(%s) = %+v, %v, want path and %q", tt.body, got, err, tt.want)
			}
		})
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	if _, err := loadServerConfig(missing); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("loadServerConfig(missing) error = %v", err)
	}
}

func TestParseCallArguments(t *testing.T) {
	for _, good := range []string{"{}", "{\"length\":0}", "{\"timezone\":\"Europe/Moscow\"}", "{\"large\":9007199254740993}"} {
		got, err := parseCallArguments(good)
		if err != nil || string(got) != good {
			t.Errorf("parseCallArguments(%q) = %q, %v", good, got, err)
		}
	}
	for _, bad := range []string{"null", "[]", "8", "{\"length\":}", "{ } { }", ""} {
		if _, err := parseCallArguments(bad); err == nil {
			t.Errorf("parseCallArguments(%q) succeeded", bad)
		}
	}
}
