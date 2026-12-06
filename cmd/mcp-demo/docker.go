package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"otsoos/internal/mcpdemo"
	"otsoos/sandbox"
)

const (
	dockerDemoImage     = "otsoos/mcp-demo:local"
	dockerSetupTimeout  = 15 * time.Second
	dockerRemoveTimeout = 10 * time.Second
	mcpExchangeTimeout  = 5 * time.Second
)

func runDockerDemo(ctx context.Context, cfg sandbox.Config, command sandbox.Command, length int, trace bool, stdout, stderr io.Writer) error {
	// A closed terminal pipeline should cancel the exchange and still remove the container.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGPIPE)
	defer stop()
	cfg.TimeoutSeconds = int(dockerSetupTimeout / time.Second)
	setupCtx, cancelSetup := context.WithTimeout(ctx, dockerSetupTimeout)
	session, err := sandbox.Create(setupCtx, cfg)
	cancelSetup()
	if errors.Is(err, sandbox.ErrImageNotFound) {
		return fmt.Errorf("образ %q отсутствует: %w\nСоберите образ командой docker build -f infra/mcp-demo/Dockerfile -t %s .",
			cfg.Image, err, cfg.Image)
	}
	if err != nil {
		return fmt.Errorf("запуск Docker-песочницы: %w", err)
	}
	fmt.Fprintf(stderr, "Контейнер MCP %s\n", session.ID())

	var traceOutput io.Writer
	if trace {
		traceOutput = stderr
	}
	var code string
	result, runErr := session.RunStream(ctx, command, mcpExchangeTimeout, func(fromServer io.Reader, toServer io.Writer) error {
		var err error
		code, err = mcpdemo.RunClient(fromServer, toServer, length, stderr, traceOutput)
		return err
	})

	cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), dockerRemoveTimeout)
	cleanupErr := session.Close(cleanupCtx)
	cancelCleanup()

	if result.Stderr != "" {
		fmt.Fprintln(stderr, strings.TrimSuffix(result.Stderr, "\n"))
	}
	if result.Truncated {
		fmt.Fprintln(stderr, "Достигнут лимит stderr сервера Docker")
	}
	if result.ExitCode != 0 {
		runErr = errors.Join(runErr, fmt.Errorf("MCP-сервер завершился с кодом %d", result.ExitCode))
	}
	if runErr == nil {
		runErr = ctx.Err()
	}
	if cleanupErr != nil {
		cleanupErr = fmt.Errorf("удаление контейнера %s: %w", session.ID(), cleanupErr)
	}
	if err := errors.Join(runErr, cleanupErr); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, code)
	return err
}
