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
	mode := flag.String("backend", "stub", "режим работы: stub или agent")
	flag.Parse()

	send, err := newBackend(*mode)
	if err == nil {
		err = cli.Run(context.Background(), os.Stdin, os.Stdout, os.Stderr, send)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newBackend(mode string) (cli.SendFunc, error) {
	switch mode {
	case "stub":
		return cli.NewStub(), nil
	case "agent":
		key := os.Getenv("LLM_GATEWAY_KEY")
		if key == "" {
			return nil, errors.New("для режима agent задайте LLM_GATEWAY_KEY")
		}
		baseURL := os.Getenv("LLM_GATEWAY_URL")
		if baseURL == "" {
			baseURL = "http://127.0.0.1:4000/v1"
		}
		client := &gateway.Client{BaseURL: baseURL, APIKey: key, Model: "assistant"}
		core := &agent.Agent{Model: client, Tools: []agent.Tool{&demotool.Challenge{}}}
		return cli.NewLocal(core), nil
	default:
		return nil, fmt.Errorf("неизвестный режим %q, используйте stub или agent", mode)
	}
}
