package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"otsoos/internal/mcp"
	"otsoos/internal/mcpdemo"
)

func runConfiguredCommand(ctx context.Context, args []string, launch mcp.Exchange, stdout io.Writer, stderr io.Writer) error {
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
	params, err := mcp.ParseArguments(arguments)
	if err != nil {
		return fmt.Errorf("--args: %w", err)
	}
	servers, err := mcp.LoadConfig(*config)
	if err != nil {
		return err
	}
	return runCatalog(ctx, servers, toolName, params, *trace, launch, stdout, stderr)
}

func runCatalog(ctx context.Context, servers []mcp.Server, toolName string, arguments json.RawMessage, trace bool, launch mcp.Exchange, stdout io.Writer, stderr io.Writer) error {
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
		var output string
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

			if toolName == "" {
				for _, tool := range tools {
					names = append(names, (mcp.Entry{Server: server, Tool: tool}).Name())
				}
				return nil
			}
			catalog := make(map[string]string, len(tools))
			for _, tool := range tools {
				catalog[(mcp.Entry{Server: server, Tool: tool}).Name()] = tool.Name
			}
			original, found := catalog[toolName]
			if !found {
				return nil
			}
			selected = true
			result, err := client.CallTool(original, arguments)
			if err != nil {
				return err
			}
			output, err = mcp.FormatResult(result)
			return err
		})
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("[%s] %w", server.ID, errors.Join(ctxErr, err))
		}
		if selected {
			if err != nil {
				return fmt.Errorf("[%s] %s: %w", server.ID, toolName, err)
			}
			_, err := fmt.Fprintln(stdout, output)
			return err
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
