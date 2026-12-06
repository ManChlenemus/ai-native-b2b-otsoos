package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"otsoos/internal/mcpdemo"
)

type Entry struct {
	Server Server
	Tool   mcpdemo.ToolDefinition
}

func (e Entry) Name() string {
	return "mcp_" + e.Server.ID + "__" + e.Tool.Name
}

var ErrNoServersReady = errors.New("ни один сервер MCP не предоставил список инструментов")

// Discover reads a startup snapshot and only publishes tools from completed sessions.
func Discover(ctx context.Context, servers []Server, exchange Exchange, stderr io.Writer) ([]Entry, error) {
	var entries []Entry
	ready := false
	for _, server := range servers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var tools []mcpdemo.ToolDefinition
		err := exchange(ctx, server, stderr, func(in io.Reader, out io.Writer) error {
			client := mcpdemo.NewClient(in, out, nil, server.ID)
			if _, err := client.Initialize(); err != nil {
				return err
			}
			var err error
			tools, err = client.ListTools()
			return err
		})
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("[%s] %w", server.ID, errors.Join(ctxErr, err))
		}
		if err != nil {
			fmt.Fprintf(stderr, "[%s] %v\n", server.ID, err)
			continue
		}
		ready = true
		for _, tool := range tools {
			entries = append(entries, Entry{Server: server, Tool: tool})
		}
	}
	if !ready {
		return nil, ErrNoServersReady
	}
	return entries, nil
}

// Call uses the discovered entry in a fresh session with its original server.
func Call(ctx context.Context, entry Entry, arguments json.RawMessage, exchange Exchange, stderr io.Writer) (string, error) {
	params, err := ParseArguments(string(arguments))
	if err != nil {
		return "", fmt.Errorf("%s: %w", entry.Name(), err)
	}
	var output string
	err = exchange(ctx, entry.Server, stderr, func(in io.Reader, out io.Writer) error {
		client := mcpdemo.NewClient(in, out, nil, entry.Server.ID)
		if _, err := client.Initialize(); err != nil {
			return err
		}
		result, err := client.CallTool(entry.Tool.Name, params)
		if err != nil {
			return err
		}
		output, err = FormatResult(result)
		return err
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", entry.Name(), err)
	}
	return output, nil
}
