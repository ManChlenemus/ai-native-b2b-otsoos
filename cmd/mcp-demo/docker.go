package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"syscall"
	"time"

	"otsoos/internal/mcp"
	"otsoos/internal/mcpdemo"
	"otsoos/sandbox"
)

const (
	dockerDemoImage    = "otsoos/mcp-demo:local"
	mcpExchangeTimeout = 5 * time.Second
)

func runDockerDemo(ctx context.Context, cfg sandbox.Config, command sandbox.Command, length int, trace bool, stdout, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGPIPE)
	defer stop()

	var traceOutput io.Writer
	if trace {
		traceOutput = stderr
	}
	var code string
	err := mcp.RunDockerExchange(ctx, cfg, command, "", mcpExchangeTimeout, stderr, func(fromServer io.Reader, toServer io.Writer) error {
		var err error
		code, err = mcpdemo.RunClient(fromServer, toServer, length, stderr, traceOutput)
		return err
	})
	if errors.Is(err, sandbox.ErrImageNotFound) {
		return fmt.Errorf("%w\nСоберите образ командой docker build -f infra/mcp-demo/Dockerfile -t %s .", err, cfg.Image)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, code)
	return err
}
