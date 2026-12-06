package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"otsoos/internal/mcpdemo"
)

type configuredExchange func(ctx context.Context, server configuredServer, stderr io.Writer, exchange func(fromServer io.Reader, toServer io.Writer) error) error

func runConfiguredCommand(ctx context.Context, args []string, launch configuredExchange, stdout io.Writer, stderr io.Writer) error {
	flags := flag.NewFlagSet("mcp-demo "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	config := flags.String("config", "", "путь к JSON-конфигурации серверов")
	trace := flags.Bool("trace", false, "показать исходные JSON-сообщения MCP")
	arguments := "{}"
	if args[0] == "call" {
		flags.StringVar(&arguments, "args", arguments, "аргументы инструмента в виде JSON-объекта")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	var toolName string
	switch args[0] {
	case "list":
		if flags.NArg() != 0 {
			return errors.New("list принимает только флаги")
		}
	case "call":
		if flags.NArg() != 1 || flags.Arg(0) == "" {
			return errors.New("call требует одно полное имя инструмента после флагов")
		}
		toolName = flags.Arg(0)
	}
	if *config == "" {
		return errors.New("укажите файл конфигурации через --config")
	}
	params, err := parseCallArguments(arguments)
	if err != nil {
		return err
	}
	servers, err := loadServerConfig(*config)
	if err != nil {
		return err
	}
	return runCatalog(ctx, servers, toolName, params, *trace, launch, stdout, stderr)
}

func runCatalog(ctx context.Context, servers []configuredServer, toolName string, arguments json.RawMessage, trace bool, launch configuredExchange, stdout io.Writer, stderr io.Writer) error {
	var traceOutput io.Writer
	if trace {
		traceOutput = stderr
	}
	ready := 0
	for _, server := range servers {
		if err := ctx.Err(); err != nil {
			return err
		}
		var names []string
		var result mcpdemo.CallResult
		var selected bool
		err := launch(ctx, server, stderr, func(in io.Reader, out io.Writer) error {
			client := mcpdemo.NewClient(in, out, traceOutput, server.ID)
			if _, err := client.Initialize(); err != nil {
				return err
			}
			tools, err := client.ListTools()
			if err != nil {
				return err
			}
			prefix := "mcp_" + server.ID + "__"
			if toolName == "" {
				for _, tool := range tools {
					names = append(names, prefix+tool.Name)
				}
				return nil
			}
			catalog := make(map[string]string, len(tools))
			for _, tool := range tools {
				catalog[prefix+tool.Name] = tool.Name
			}
			original, found := catalog[toolName]
			if !found {
				return nil
			}
			selected = true
			result, err = client.CallTool(original, arguments)
			if err != nil {
				return err
			}
			if result.IsError {
				if text, ok := toolText(result.Content); ok && text != "" {
					return errors.New(text)
				}
				return fmt.Errorf("инструмент вернул isError: true: %s", result.Raw)
			}
			return nil
		})
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("[%s] %w", server.ID, errors.Join(ctxErr, err))
		}
		if selected {
			if err != nil {
				return fmt.Errorf("[%s] %s: %w", server.ID, toolName, err)
			}
			return writeToolResult(stdout, result)
		}
		if err != nil {
			fmt.Fprintf(stderr, "[%s] %v\n", server.ID, err)
			continue
		}
		ready++
		for _, name := range names {
			if _, err := fmt.Fprintln(stdout, name); err != nil {
				return err
			}
		}
	}
	if ready == 0 {
		if toolName != "" {
			return fmt.Errorf("ни один сервер MCP не доступен для вызова %s", toolName)
		}
		return errors.New("ни один сервер MCP не предоставил список инструментов")
	}
	if toolName != "" {
		return fmt.Errorf("инструмент %s не найден", toolName)
	}
	return nil
}

func writeToolResult(out io.Writer, result mcpdemo.CallResult) error {
	if result.StructuredContent != nil {
		_, err := fmt.Fprintln(out, string(result.StructuredContent))
		return err
	}
	if text, ok := toolText(result.Content); ok {
		_, err := fmt.Fprintln(out, text)
		return err
	}
	_, err := fmt.Fprintln(out, string(result.Raw))
	return err
}

func toolText(content []json.RawMessage) (string, bool) {
	if len(content) == 0 {
		return "", false
	}
	var texts []string
	for _, raw := range content {
		var block struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
		}
		if err := json.Unmarshal(raw, &block); err != nil || block.Type != "text" || block.Text == nil {
			return "", false
		}
		texts = append(texts, *block.Text)
	}
	return strings.Join(texts, "\n"), true
}
