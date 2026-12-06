package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"otsoos/internal/mcpdemo"
)

func TestRunDemo(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := demoChild("server")
		var stdout, stderr bytes.Buffer

		if err := runDemo(ctx, cmd, 6, false, &stdout, &stderr); err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`^[0-9]{6}\n$`).MatchString(stdout.String()) {
			t.Fatalf("unexpected stdout %q", stdout.String())
		}
		if strings.Contains(stderr.String(), `"jsonrpc"`) {
			t.Fatalf("unexpected trace on stderr: %s", &stderr)
		}
		if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
			t.Fatalf("server was not reaped after success: %v", cmd.ProcessState)
		}
	})

	t.Run("tool error", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := demoChild("server")
		var stdout, stderr bytes.Buffer

		err := runDemo(ctx, cmd, 0, true, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "от 1 до 64") || stdout.Len() != 0 {
			t.Fatalf("stdout = %q, error = %v", stdout.String(), err)
		}
		if !strings.Contains(stderr.String(), `"isError":true`) {
			t.Fatalf("missing tool failure in trace: %s", &stderr)
		}
		if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
			t.Fatalf("server was not reaped after tool failure: %v", cmd.ProcessState)
		}
	})
}

func TestRunDemoTimeout(t *testing.T) {
	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		ready := &childReady{done: make(chan struct{})}
		cmd := demoChild("hang")
		cmd.Stderr = ready

		checkInterruptedRun(t, ctx, cmd, ready.done, context.DeadlineExceeded)
	})

	t.Run("cancel", func(t *testing.T) {
		limit, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		ctx, cancel := context.WithCancel(limit)
		defer cancel()
		ready := &childReady{done: make(chan struct{})}
		cmd := demoChild("hang")
		cmd.Stderr = ready
		go func() {
			select {
			case <-ready.done:
				cancel()
			case <-limit.Done():
			}
		}()

		checkInterruptedRun(t, ctx, cmd, ready.done, context.Canceled)
	})
}

func checkInterruptedRun(t *testing.T, ctx context.Context, cmd *exec.Cmd, ready <-chan struct{}, want error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := runDemo(ctx, cmd, 6, false, &stdout, &stderr)
	select {
	case <-ready:
	default:
		t.Fatal("child did not start before the deadline")
	}
	if !errors.Is(err, want) || stdout.Len() != 0 {
		t.Fatalf("stdout = %q, error = %v, want %v", stdout.String(), err, want)
	}
	if cmd.ProcessState == nil {
		t.Fatal("child was not reaped")
	}
	if exit := cmd.ProcessState.ExitCode(); exit == 0 || exit == 2 {
		t.Fatalf("child exited on its own instead of being terminated: %v", cmd.ProcessState)
	}
}

type childReady struct {
	data     bytes.Buffer
	done     chan struct{}
	signaled bool
}

func (r *childReady) Write(data []byte) (int, error) {
	if !r.signaled {
		r.data.Write(data)
		if strings.Contains(r.data.String(), "ready\n") {
			r.signaled = true
			close(r.done)
		}
	}
	return len(data), nil
}

func demoChild(mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestDemoChild$")
	// The race runtime normally waits one second before exit, competing with
	// the production shutdown grace period when the test binary is the server.
	cmd.Env = append(cmd.Environ(), "OTSOOS_MCP_DEMO_TEST_CHILD="+mode,
		"GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	return cmd
}

func TestDemoChild(t *testing.T) {
	switch os.Getenv("OTSOOS_MCP_DEMO_TEST_CHILD") {
	case "server":
		if err := mcpdemo.RunServer(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case "hang":
		signal.Ignore(syscall.SIGTERM)
		fmt.Fprintln(os.Stderr, "ready")
		time.Sleep(30 * time.Second)
		os.Exit(2)
	}
}
