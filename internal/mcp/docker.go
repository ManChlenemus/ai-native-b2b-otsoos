package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"otsoos/sandbox"
)

const (
	dockerSetupTimeout        = 15 * time.Second
	dockerRemoveTimeout       = 10 * time.Second
	configuredExchangeTimeout = 15 * time.Second
)

// Exchange runs a configured server for the lifetime of its stdio callback.
type Exchange func(ctx context.Context, server Server, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error

func RunDocker(ctx context.Context, server Server, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error {
	cfg := sandbox.DefaultConfig()
	cfg.Image = server.Image
	return RunDockerExchange(ctx, cfg, sandbox.Command{Args: server.Command}, server.ID, configuredExchangeTimeout, stderr, exchange)
}

func RunDockerExchange(ctx context.Context, cfg sandbox.Config, command sandbox.Command, serverID string, exchangeTimeout time.Duration, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error {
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
