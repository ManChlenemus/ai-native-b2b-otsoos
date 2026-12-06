package sandbox

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
)

func TestRunStreamIntegration(t *testing.T) {
	if os.Getenv("MCP_DOCKER_INTEGRATION") != "1" {
		t.Skip("requires Docker and the otsoos/mcp-demo:local image")
	}

	t.Run("duplex and drain", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cfg := DefaultConfig()
		cfg.OutputBytes = len("stderr-marker")
		session := openStreamTestSession(t, ctx, cfg)
		cmd := Command{Args: []string{"sh", "-c", `
			printf 'ready\n'
			IFS= read -r line || exit 2
			printf '%s\n' "$line"
			printf 'stderr-marker-more\n' >&2
			cat >/dev/null
			printf 'late stdout\n'
			exit 7
		`}}

		result, err := session.RunStream(ctx, cmd, 5*time.Second, func(stdout io.Reader, stdin io.Writer) error {
			reader := bufio.NewReader(stdout)
			if line, err := reader.ReadString('\n'); line != "ready\n" || err != nil {
				return fmt.Errorf("ready line = %q, error = %v", line, err)
			}
			if _, err := io.WriteString(stdin, "client argument\n"); err != nil {
				return err
			}
			if line, err := reader.ReadString('\n'); line != "client argument\n" || err != nil {
				return fmt.Errorf("echo = %q, error = %v", line, err)
			}
			return nil
		})
		if err != nil || result.ExitCode != 7 || result.Stderr != "stderr-marker" || !result.Truncated || result.Stdout != "" {
			t.Fatalf("stream result = %+v, error = %v", result, err)
		}
	})

	t.Run("cancel a blocked reader", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		session := openStreamTestSession(t, ctx, DefaultConfig())
		cmd := Command{Args: []string{"sh", "-c", `printf 'ready\n'; exec sleep 300`}}
		ready := false

		_, err := session.RunStream(ctx, cmd, 5*time.Second, func(stdout io.Reader, _ io.Writer) error {
			reader := bufio.NewReader(stdout)
			if line, err := reader.ReadString('\n'); line != "ready\n" || err != nil {
				return fmt.Errorf("ready line = %q, error = %v", line, err)
			}
			ready = true
			cancel()
			_, err := reader.ReadByte()
			return err
		})
		if !ready || !errors.Is(err, context.Canceled) {
			t.Fatalf("ready = %t, error = %v, want context cancellation", ready, err)
		}
	})
}

func openStreamTestSession(t *testing.T, ctx context.Context, cfg Config) *Session {
	t.Helper()
	cfg.Image = "otsoos/mcp-demo:local"
	cfg.TimeoutSeconds = 15
	session, err := Create(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := session.Close(cleanupCtx); err != nil {
			t.Errorf("remove sandbox: %v", err)
		}
	})
	if session.ID() == "" {
		t.Fatal("missing sandbox ID")
	}
	return session
}
