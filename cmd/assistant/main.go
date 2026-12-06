package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"otsoos/internal/agent"
	"otsoos/internal/cli"
	"otsoos/internal/demotool"
	"otsoos/internal/gateway"
)

func main() {
	mode := flag.String("backend", "stub", "режим работы: stub, agent или service")
	serviceOutput := flag.String("service-output", "sse", "вывод в режиме service: sse или poll")
	flag.Parse()

	if err := run(context.Background(), *mode, *serviceOutput); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, mode, serviceOutput string) error {
	switch mode {
	case "stub":
		return cli.RunWithResume(ctx, os.Stdin, os.Stdout, os.Stderr, cli.NewStub())
	case "service":
		baseURL := os.Getenv("OTSOOS_SERVICE_URL")
		if baseURL == "" {
			baseURL = "http://127.0.0.1:8080"
		}
		token := os.Getenv("OTSOOS_SERVICE_TOKEN")
		var backend cli.TaskBackend
		var err error
		switch serviceOutput {
		case "sse":
			backend, err = cli.NewService(baseURL, token)
		case "poll":
			backend, err = cli.NewPollingService(baseURL, token)
		default:
			return fmt.Errorf("неизвестный формат service-output %q, используйте sse или poll", serviceOutput)
		}
		if err != nil {
			return err
		}
		return cli.RunWithResume(ctx, os.Stdin, os.Stdout, os.Stderr, backend)
	case "agent":
		key := os.Getenv("LLM_GATEWAY_KEY")
		if key == "" {
			return errors.New("для режима agent задайте LLM_GATEWAY_KEY")
		}
		baseURL := os.Getenv("LLM_GATEWAY_URL")
		if baseURL == "" {
			baseURL = "http://127.0.0.1:4000/v1"
		}
		client := &gateway.Client{BaseURL: baseURL, APIKey: key, Model: "assistant"}
		core := &agent.Agent{Model: client, Tools: []agent.Tool{&demotool.Challenge{}}}
		var runner cli.Runner = core
		calendar, location, err := configureCalendar(ctx, os.Stderr)
		if err != nil {
			return err
		}
		if calendar != nil {
			core.Tools = append(core.Tools, calendar)
			runner = calendarRunner{Runner: core, location: location}
		}
		return cli.Run(ctx, os.Stdin, os.Stdout, os.Stderr, cli.NewLocal(runner))
	default:
		return fmt.Errorf("неизвестный режим %q, используйте stub, agent или service", mode)
	}
}
