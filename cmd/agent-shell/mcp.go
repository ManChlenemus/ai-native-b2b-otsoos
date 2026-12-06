package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"otsoos/internal/agent"
	"otsoos/internal/mcp"
)

type mcpChatOptions struct {
	configPath *string
	exchange   mcp.Exchange
	stderr     io.Writer
}

func loadMCPCatalog(ctx context.Context, options mcpChatOptions) ([]mcp.Entry, error) {
	if options.configPath == nil {
		return nil, nil
	}
	path := *options.configPath
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("--mcp-config требует путь к файлу конфигурации MCP")
	}
	servers, err := mcp.LoadConfig(path)
	if err != nil {
		return nil, err
	}
	entries, err := mcp.Discover(ctx, servers, options.exchange, options.stderr)
	if errors.Is(err, mcp.ErrNoServersReady) {
		fmt.Fprintf(options.stderr, "Предупреждение: %v. Чат откроется со штатными инструментами.\n", err)
		return nil, nil
	}
	return entries, err
}

type chatMCPTool struct {
	entry    mcp.Entry
	exchange mcp.Exchange
	stderr   io.Writer
}

func (t chatMCPTool) Definition() agent.Definition {
	return agent.Definition{
		Type: "function",
		Function: agent.FunctionDefinition{
			Name: t.entry.Name(), Description: t.entry.Tool.Description, Parameters: t.entry.Tool.InputSchema,
		},
	}
}

func (t chatMCPTool) Execute(ctx context.Context, arguments json.RawMessage) (string, error) {
	return mcp.Call(ctx, t.entry, arguments, t.exchange, t.stderr)
}

var chatMCPName = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

func registerMCPTools(entries []mcp.Entry, builtins []agent.Tool, options mcpChatOptions) []agent.Tool {
	if len(entries) == 0 {
		return nil
	}
	reserved := make(map[string]bool, len(builtins)+len(entries))
	for _, tool := range builtins {
		reserved[tool.Definition().Function.Name] = true
	}
	var tools []agent.Tool
	for _, entry := range entries {
		name := entry.Name()
		var schema struct {
			Type string `json:"type"`
		}
		switch {
		case !chatMCPName.MatchString(name):
			fmt.Fprintf(options.stderr, "[%s] инструмент %q пропущен: имя несовместимо со шлюзом\n", entry.Server.ID, name)
		case json.Unmarshal(entry.Tool.InputSchema, &schema) != nil || schema.Type != "object":
			fmt.Fprintf(options.stderr, "[%s] инструмент %q пропущен: схема аргументов должна описывать JSON-объект\n", entry.Server.ID, name)
		case reserved[name]:
			fmt.Fprintf(options.stderr, "[%s] инструмент %q пропущен: имя уже используется\n", entry.Server.ID, name)
		default:
			reserved[name] = true
			tools = append(tools, chatMCPTool{entry: entry, exchange: options.exchange, stderr: options.stderr})
		}
	}
	return tools
}
