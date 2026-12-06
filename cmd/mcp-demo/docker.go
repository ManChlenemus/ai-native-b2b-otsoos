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
	dockerDemoImage           = "otsoos/mcp-demo:local"
	dockerSetupTimeout        = 15 * time.Second
	dockerRemoveTimeout       = 10 * time.Second
	mcpExchangeTimeout        = 5 * time.Second
	configuredExchangeTimeout = 15 * time.Second
)

func runDockerDemo(ctx context.Context, cfg sandbox.Config, command sandbox.Command, length int, trace bool, stdout, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGPIPE)
	defer stop()

	var traceOutput io.Writer
	if trace {
		traceOutput = stderr
	}
	var code string
	err := runDockerExchange(ctx, cfg, command, "", mcpExchangeTimeout, stderr, func(fromServer io.Reader, toServer io.Writer) error {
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

func runConfiguredDocker(ctx context.Context, server configuredServer, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error {
	cfg := sandbox.DefaultConfig()
	cfg.Image = server.Image
	return runDockerExchange(ctx, cfg, sandbox.Command{Args: server.Command}, server.ID, configuredExchangeTimeout, stderr, exchange)
}

func runDockerExchange(ctx context.Context, cfg sandbox.Config, command sandbox.Command, serverID string, exchangeTimeout time.Duration, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error {
	cfg.TimeoutSeconds = int(dockerSetupTimeout / time.Second)
	setupCtx, cancelSetup := context.WithTimeout(ctx, dockerSetupTimeout)
	session, err := sandbox.Create(setupCtx, cfg)
	cancelSetup()
	if errors.Is(err, sandbox.ErrImageNotFound) {
		return fmt.Errorf("образ %q отсутствует: %w", cfg.Image, err)
	}
	if err != nil {
		return fmt.Errorf("запуск Docker-песочницы: %w", err)
	}

	var prefix string
	if serverID != "" {
		prefix = "[" + serverID + "] "
	}
	fmt.Fprintf(stderr, "Контейнер MCP %s%s\n", prefix, session.ID())
	result, runErr := session.RunStream(ctx, command, exchangeTimeout, exchange)

	cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), dockerRemoveTimeout)
	cleanupErr := session.Close(cleanupCtx)
	cancelCleanup()

	if result.Stderr != "" {
		diagnostics := strings.TrimSuffix(result.Stderr, "\n")
		fmt.Fprintln(stderr, prefix+strings.ReplaceAll(diagnostics, "\n", "\n"+prefix))
	}
	if result.Truncated {
		fmt.Fprintln(stderr, prefix+"Достигнут лимит stderr сервера Docker")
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
	return errors.Join(runErr, cleanupErr)
}
