package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"otsoos/internal/mcp"
	"otsoos/internal/mcpdemo"
	"otsoos/sandbox"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "serve" {
		if len(args) != 1 {
			return errors.New("режим serve запускается без дополнительных аргументов")
		}
		return mcpdemo.RunServer(stdin, stdout)
	}

	if len(args) > 0 && (args[0] == "list" || args[0] == "call") {
		signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGPIPE)
		defer stop()
		return runConfiguredCommand(signalCtx, args, mcp.RunDocker, stdout, stderr)
	}

	flags := flag.NewFlagSet("mcp-demo", flag.ContinueOnError)
	flags.SetOutput(stderr)
	length := flags.Int("length", 6, "количество цифр в проверочном коде")
	trace := flags.Bool("trace", false, "показать исходные JSON-сообщения MCP")
	useDocker := flags.Bool("docker", false, "запустить сервер в Docker-песочнице")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("неожиданный аргумент: %s", flags.Arg(0))
	}

	signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *useDocker {
		cfg := sandbox.DefaultConfig()
		cfg.Image = dockerDemoImage
		command := sandbox.Command{Args: []string{"/usr/local/bin/mcp-demo", "serve"}}
		return runDockerDemo(signalCtx, cfg, command, *length, *trace, stdout, stderr)
	}

	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("путь к исполняемому файлу: %w", err)
	}
	sessionCtx, cancel := context.WithTimeout(signalCtx, mcpExchangeTimeout)
	defer cancel()
	cmd := exec.Command(executable, "serve")
	cmd.Stderr = stderr

	return runDemo(sessionCtx, cmd, *length, *trace, stdout, stderr)
}

func runDemo(ctx context.Context, cmd *exec.Cmd, length int, trace bool, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	toServer, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("открытие stdin сервера: %w", err)
	}
	defer toServer.Close()
	fromServer, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("открытие stdout сервера: %w", err)
	}
	defer fromServer.Close()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("запуск демо-сервера: %w", err)
	}

	var traceOutput io.Writer
	if trace {
		traceOutput = stderr
	}
	type exchange struct {
		code string
		err  error
	}
	done := make(chan exchange, 1)
	go func() {
		code, err := mcpdemo.RunClient(fromServer, toServer, length, stderr, traceOutput)
		done <- exchange{code: code, err: err}
	}()

	var result exchange
	select {
	case result = <-done:
	case <-ctx.Done():
		// Closing both pipes releases a blocked client read or write.
		toServer.Close()
		fromServer.Close()
		result = <-done
	}
	// Read completion precedes Wait, which also closes the pipes.
	toServer.Close()
	fromServer.Close()
	waitErr := waitForServer(cmd)

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("сеанс MCP: %w", err)
	}
	if result.err != nil {
		return result.err
	}
	if waitErr != nil {
		return fmt.Errorf("завершение демо-сервера: %w", waitErr)
	}
	_, err = fmt.Fprintln(stdout, result.code)
	return err
}

func waitForServer(cmd *exec.Cmd) error {
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	select {
	case err := <-exited:
		return err
	case <-time.After(time.Second):
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-exited:
		return err
	case <-time.After(time.Second):
	}
	_ = cmd.Process.Kill()
	return <-exited
}
