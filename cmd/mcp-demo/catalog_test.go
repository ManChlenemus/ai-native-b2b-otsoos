package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
)

const catalogInit = "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{\"tools\":{}},\"serverInfo\":{\"name\":\"test\",\"version\":\"1\"}}}\n"
const catalogList = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"get_challenge\",\"inputSchema\":{\"type\":\"object\"}}]}}\n"
const catalogCode = "{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"07319045\"}]}}\n"

type catalogFixture struct {
	opened   []string
	requests map[string]string
	replies  map[string]string
	openErr  map[string]error
	closeErr map[string]error
}

func (f *catalogFixture) launch(_ context.Context, server configuredServer, _ io.Writer, exchange func(io.Reader, io.Writer) error) error {
	f.opened = append(f.opened, server.ID)
	if err := f.openErr[server.ID]; err != nil {
		return err
	}
	var outbound bytes.Buffer
	err := exchange(strings.NewReader(f.replies[server.ID]), &outbound)
	if f.requests == nil {
		f.requests = make(map[string]string)
	}
	f.requests[server.ID] = outbound.String()
	return errors.Join(err, f.closeErr[server.ID])
}

func TestRunConfiguredCommandValidation(t *testing.T) {
	example := "../../infra/mcp-demo/servers.example.json"
	for _, args := range [][]string{
		{"list"}, {"call", "--config", example}, {"list", "--config", example, "extra"},
		{"list", "--config", example, "--args", "{}"},
		{"call", "--config", example, "--args", "[]", "mcp_demo-a__get_challenge"},
		{"call", "--config", example, ""},
	} {
		f := catalogFixture{}
		if err := runConfiguredCommand(context.Background(), args, f.launch, io.Discard, io.Discard); err == nil || len(f.opened) != 0 {
			t.Errorf("args %q: error = %v, launched %v", args, err, f.opened)
		}
	}
	f := catalogFixture{replies: map[string]string{"demo-a": catalogInit + catalogList + catalogCode}}
	if err := runConfiguredCommand(context.Background(), []string{"call", "--help"}, f.launch, io.Discard, io.Discard); err != nil || len(f.opened) != 0 {
		t.Fatalf("help: error = %v, launched %v", err, f.opened)
	}
	if err := runConfiguredCommand(context.Background(), []string{"call", "--config", example, "mcp_demo-a__get_challenge"}, f.launch, io.Discard, io.Discard); err != nil ||
		!strings.Contains(f.requests["demo-a"], "\"arguments\":{}") {
		t.Fatalf("default arguments: error = %v, requests %s", err, f.requests)
	}
}

func TestRunCatalogList(t *testing.T) {
	servers := []configuredServer{{ID: "demo-a"}, {ID: "demo-b"}}
	for _, tt := range []struct {
		name, first, second, want, diagnostic string
		closeFirst                            bool
		wantError                             bool
	}{
		{"ordered", catalogList, catalogList, "mcp_demo-a__get_challenge\nmcp_demo-b__get_challenge\n", "", false, false},
		{"partial catalog", strings.Replace(catalogList, "\"tools\":", "\"nextCursor\":\"next\",\"tools\":", 1), catalogList, "mcp_demo-b__get_challenge\n", "[demo-a]", false, false},
		{"failed cleanup", catalogList, catalogList, "mcp_demo-b__get_challenge\n", "[demo-a]", true, false},
		{"empty catalog", "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[]}}\n", "", "", "[demo-b]", false, false},
		{"none ready", "", "", "", "[demo-b]", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := catalogFixture{replies: map[string]string{"demo-a": catalogInit + tt.first, "demo-b": catalogInit + tt.second}}
			if tt.closeFirst {
				f.closeErr = map[string]error{"demo-a": errors.New("remove failed")}
			}
			var out, diagnostics bytes.Buffer
			err := runCatalog(context.Background(), servers, "", nil, false, f.launch, &out, &diagnostics)
			if (err != nil) != tt.wantError || out.String() != tt.want ||
				!strings.Contains(diagnostics.String(), tt.diagnostic) {
				t.Fatalf("stdout %q, stderr %q, error %v", &out, &diagnostics, err)
			}
		})
	}
}

func TestRunCatalogCall(t *testing.T) {
	servers := []configuredServer{{ID: "missing"}, {ID: "demo-a"}, {ID: "demo-b"}, {ID: "later"}}
	for _, tt := range []struct {
		name, target, reply, wantOut, wantError string
		cleanupFailure                          bool
	}{
		{"routes one call", "mcp_demo-b__get_challenge", catalogCode, "07319045\n", "", false},
		{"unknown", "mcp_demo-b__unknown", "", "", "mcp_demo-b__unknown", false},
		{"tool failure", "mcp_demo-b__get_challenge", "{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"too short\"}],\"isError\":true}}\n", "", "too short", false},
		{"rpc failure", "mcp_demo-b__get_challenge", "{\"jsonrpc\":\"2.0\",\"id\":3,\"error\":{\"code\":-32602,\"message\":\"invalid\"}}\n", "", "-32602", false},
		{"cleanup failure", "mcp_demo-b__get_challenge", catalogCode, "", "remove failed", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := catalogFixture{
				replies: map[string]string{"demo-a": catalogInit + catalogList, "demo-b": catalogInit + catalogList + tt.reply, "later": catalogInit + catalogList},
				openErr: map[string]error{"missing": errors.New("image is missing")},
			}
			if tt.cleanupFailure {
				f.closeErr = map[string]error{"demo-b": errors.New("remove failed")}
			}
			var out, diag bytes.Buffer
			err := runCatalog(context.Background(), servers, tt.target, json.RawMessage("{\"length\":8}"), true, f.launch, &out, &diag)
			if out.String() != tt.wantOut || !strings.Contains(diag.String(), "[missing]") ||
				(tt.wantError == "" && err != nil) ||
				(tt.wantError != "" && (err == nil || !strings.Contains(err.Error(), tt.wantError) || !strings.Contains(err.Error(), tt.target))) {
				t.Fatalf("stdout %q, stderr %q, error %v", &out, &diag, err)
			}
			for id, messages := range f.requests {
				want := 0
				if id == "demo-b" && tt.reply != "" {
					want = 1
					if !strings.Contains(messages, "\"name\":\"get_challenge\"") || !strings.Contains(messages, "\"arguments\":{\"length\":8}") {
						t.Fatalf("incorrect tools/call: %s", messages)
					}
				}
				if got := strings.Count(messages, "\"method\":\"tools/call\""); got != want {
					t.Errorf("server %s received %d calls, want %d: %s", id, got, want, messages)
				}
			}
			wantOpened := []string{"missing", "demo-a", "demo-b"}
			if tt.reply == "" {
				wantOpened = append(wantOpened, "later")
			}
			if !reflect.DeepEqual(f.opened, wantOpened) {
				t.Fatalf("opened %v, want %v", f.opened, wantOpened)
			}
		})
	}
	t.Run("cancel stops iteration", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var opened []string
		launch := func(_ context.Context, server configuredServer, _ io.Writer, _ func(io.Reader, io.Writer) error) error {
			opened = append(opened, server.ID)
			cancel()
			return context.Canceled
		}
		if err := runCatalog(ctx, servers, "mcp_demo-b__get_challenge", json.RawMessage("{}"), false, launch, io.Discard, io.Discard); !errors.Is(err, context.Canceled) || len(opened) != 1 {
			t.Fatalf("opened %v, error %v", opened, err)
		}
	})
}

func TestRunCatalogResultOutput(t *testing.T) {
	const structured = "{\"content\":[{\"type\":\"text\",\"text\":\"ignored\"}],\"structuredContent\":{\"timezone\":\"Europe/Moscow\"}}"
	const texts = "{\"content\":[{\"type\":\"text\",\"text\":\"first\"},{\"type\":\"text\",\"text\":\"second\"}]}"
	const mixed = "{\"content\":[{\"type\":\"text\",\"text\":\"first\"},{\"type\":\"image\",\"data\":\"AA==\",\"mimeType\":\"image/png\"}]}"
	for _, tt := range []struct{ name, result, want string }{
		{"structured", structured, "{\"timezone\":\"Europe/Moscow\"}\n"},
		{"text", texts, "first\nsecond\n"},
		{"mixed", mixed, mixed + "\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response := fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":%s}\n", tt.result)
			f := catalogFixture{replies: map[string]string{"test": catalogInit + catalogList + response}}
			var out, diag bytes.Buffer
			err := runCatalog(context.Background(), []configuredServer{{ID: "test"}}, "mcp_test__get_challenge", json.RawMessage("{}"), true, f.launch, &out, &diag)
			if err != nil || out.String() != tt.want || !strings.Contains(diag.String(), "[test] server -> client") {
				t.Fatalf("stdout %q, stderr %q, error %v", &out, &diag, err)
			}
		})
	}
}
