package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

const initializeReply = "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{\"tools\":{}},\"serverInfo\":{\"name\":\"test\",\"version\":\"1\"}}}\n"
const toolJSON = "{\"name\":\"get_challenge\",\"description\":\"digits\",\"inputSchema\":{\"type\":\"object\"}}"

func TestDiscover(t *testing.T) {
	servers := []Server{{ID: "partial"}, {ID: "closed"}, {ID: "good"}}
	const firstPage = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[" + toolJSON + "],\"nextCursor\":\"next\"}}\n"
	const secondPage = "{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"tools\":[{\"name\":\"other\",\"inputSchema\":{\"type\":\"object\"}}]}}\n"
	requests := make(map[string]string)
	var order []string
	exchange := func(_ context.Context, server Server, _ io.Writer, run func(io.Reader, io.Writer) error) error {
		order = append(order, server.ID)
		reply := initializeReply + firstPage
		if server.ID != "partial" {
			reply += secondPage
		}
		var outbound bytes.Buffer
		err := run(strings.NewReader(reply), &outbound)
		requests[server.ID] = outbound.String()
		if server.ID == "closed" {
			return errors.New("remove failed")
		}
		return err
	}
	var diagnostics bytes.Buffer
	entries, err := Discover(context.Background(), servers, exchange, &diagnostics)
	if err != nil || len(entries) != 2 || entries[0].Name() != "mcp_good__get_challenge" ||
		entries[1].Name() != "mcp_good__other" || entries[0].Tool.Description != "digits" ||
		!strings.Contains(diagnostics.String(), "[partial]") || !strings.Contains(diagnostics.String(), "[closed]") ||
		!reflect.DeepEqual(order, []string{"partial", "closed", "good"}) {
		t.Fatalf("entries %+v, diagnostics %q, order %v, error %v", entries, &diagnostics, order, err)
	}
	if got := requests["good"]; !strings.Contains(got, "\"method\":\"notifications/initialized\"") ||
		!strings.Contains(got, "\"params\":{\"cursor\":\"next\"}") {
		t.Fatalf("discovery exchange: %s", got)
	}
	if entries, err := Discover(context.Background(), servers[:2], exchange, io.Discard); entries != nil || !errors.Is(err, ErrNoServersReady) {
		t.Fatalf("no ready server: entries %v, error %v", entries, err)
	}
	empty := func(_ context.Context, _ Server, _ io.Writer, run func(io.Reader, io.Writer) error) error {
		return run(strings.NewReader(initializeReply+"{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[]}}\n"), io.Discard)
	}
	if entries, err := Discover(context.Background(), servers[:1], empty, io.Discard); len(entries) != 0 || err != nil {
		t.Fatalf("empty response: entries %v, error %v", entries, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var contacted []string
	cancelling := func(_ context.Context, server Server, _ io.Writer, _ func(io.Reader, io.Writer) error) error {
		contacted = append(contacted, server.ID)
		cancel()
		return context.Canceled
	}
	if entries, err := Discover(ctx, servers, cancelling, io.Discard); entries != nil ||
		!errors.Is(err, context.Canceled) || len(contacted) != 1 {
		t.Fatalf("cancel: entries %v, contacted %v, error %v", entries, contacted, err)
	}
}

func TestCall(t *testing.T) {
	entry := Entry{Server: Server{ID: "demo-b", Image: "some:image"}}
	if err := json.Unmarshal([]byte(toolJSON), &entry.Tool); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, args, reply, result, cause string
		cleanup                          bool
	}{
		{"success", "{\"length\":8}", "{\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"07319045\"}]}}", "07319045", "", false},
		{"bad args", "[]", "", "", "JSON", false},
		{"tool error", "{\"length\":0}", "{\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"длина\"}],\"isError\":true}}", "", "длина", false},
		{"rpc error", "{}", "{\"error\":{\"code\":-32602,\"message\":\"wrong arguments\"}}", "", "wrong arguments", false},
		{"cleanup", "{\"length\":8}", "{\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"07319045\"}]}}", "", "remove failed", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var outbound bytes.Buffer
			started := 0
			exchange := func(_ context.Context, server Server, _ io.Writer, run func(io.Reader, io.Writer) error) error {
				started++
				if server.ID != "demo-b" {
					t.Fatalf("wrong server: %+v", server)
				}
				reply := "{\"jsonrpc\":\"2.0\",\"id\":2," + strings.TrimPrefix(tt.reply, "{") + "\n"
				err := run(strings.NewReader(initializeReply+reply), &outbound)
				if tt.cleanup {
					return errors.Join(err, errors.New("remove failed"))
				}
				return err
			}
			got, err := Call(context.Background(), entry, json.RawMessage(tt.args), exchange, io.Discard)
			if got != tt.result || (tt.cause == "" && err != nil) ||
				(tt.cause != "" && (err == nil || !strings.Contains(err.Error(), tt.cause))) {
				t.Fatalf("Call = %q, %v, want %q and cause %q", got, err, tt.result, tt.cause)
			}
			if tt.reply == "" {
				if started != 0 {
					t.Fatalf("invalid arguments opened %d sessions", started)
				}
				return
			}
			if started != 1 || strings.Contains(outbound.String(), "\"tools/list\"") ||
				!strings.Contains(outbound.String(), "\"name\":\"get_challenge\"") ||
				!strings.Contains(outbound.String(), "\"arguments\":"+tt.args) {
				t.Fatalf("started = %d, wire = %s", started, &outbound)
			}
		})
	}
}
