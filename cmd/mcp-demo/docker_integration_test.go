package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"otsoos/sandbox"
)

func TestRunDockerDemoIntegration(t *testing.T) {
	if os.Getenv("MCP_DOCKER_INTEGRATION") != "1" {
		t.Skip("requires Docker and the otsoos/mcp-demo:local image")
	}
	docker, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docker.Close() })

	cfg := sandbox.DefaultConfig()
	cfg.Image = "otsoos/mcp-demo:local"
	serve := sandbox.Command{Args: []string{"sh", "-c", `printf 'server fixture stderr\n' >&2; exec /usr/local/bin/mcp-demo serve`}}

	t.Run("success", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		log := newDockerTestLog(t, docker)
		var stdout bytes.Buffer
		checkBeforeWrite := dockerTestWriter(func(data []byte) (int, error) {
			assertDockerContainerRemoved(t, docker, log.id)
			return stdout.Write(data)
		})

		if err := runDockerDemo(ctx, cfg, serve, 8, true, checkBeforeWrite, log); err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`^[0-9]{8}\n$`).MatchString(stdout.String()) {
			t.Fatalf("unexpected stdout: %q", stdout.String())
		}
		if !strings.Contains(log.String(), "server fixture stderr") ||
			!strings.Contains(log.String(), `"arguments":{"length":8}`) ||
			!strings.Contains(log.String(), `"text":"`+strings.TrimSpace(stdout.String())+`"`) {
			t.Fatalf("missing diagnostics, call or matching result in stderr: %s", log)
		}
		assertDockerContainerRemoved(t, docker, log.id)
	})

	t.Run("tool_error", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		log := newDockerTestLog(t, docker)
		var stdout bytes.Buffer

		err := runDockerDemo(ctx, cfg, serve, 0, true, &stdout, log)
		if err == nil || !strings.Contains(err.Error(), "от 1 до 64") || stdout.Len() != 0 ||
			!strings.Contains(log.String(), `"arguments":{"length":0}`) ||
			!strings.Contains(log.String(), `"isError":true`) {
			t.Fatalf("stdout = %q, error = %v, stderr = %s", &stdout, err, log)
		}
		assertDockerContainerRemoved(t, docker, log.id)
	})

	t.Run("missing_image", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		missing := cfg
		missing.Image = fmt.Sprintf("otsoos/mcp-demo-missing:%d", time.Now().UnixNano())
		if _, err := docker.ImageInspect(ctx, missing.Image); !errdefs.IsNotFound(err) {
			t.Fatalf("cannot establish missing image, inspect = %v", err)
		}
		log := newDockerTestLog(t, docker)
		var stdout bytes.Buffer

		err := runDockerDemo(ctx, missing, serve, 6, false, &stdout, log)
		if !errors.Is(err, sandbox.ErrImageNotFound) || !strings.Contains(err.Error(), missing.Image) ||
			!strings.Contains(err.Error(), "docker build -f infra/mcp-demo/Dockerfile") || stdout.Len() != 0 || log.id != "" {
			t.Fatalf("stdout = %q, error = %v, stderr = %s", &stdout, err, log)
		}
	})

	t.Run("attach_failure", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		log := newDockerTestLog(t, docker)
		var stdout bytes.Buffer
		cmd := sandbox.Command{Args: []string{"/no-such-mcp-server"}}

		if err := runDockerDemo(ctx, cfg, cmd, 6, false, &stdout, log); err == nil || stdout.Len() != 0 {
			t.Fatalf("stdout = %q, error = %v", &stdout, err)
		}
		assertDockerContainerRemoved(t, docker, log.id)
	})

	hang := sandbox.Command{Args: []string{"sh", "-c", `
		IFS= read -r request || exit 2
		printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}}'
		exec sleep 300
	`}}
	for _, test := range []struct {
		name string
		want error
	}{
		{name: "cancel", want: context.Canceled},
		{name: "timeout", want: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			log := newDockerTestLog(t, docker)
			ready := false
			log.onReady = func() {
				ready = true
				checkDockerIsolation(t, docker, log.id, cfg.Image)
				if test.want == context.Canceled {
					cancel()
				}
			}
			var stdout bytes.Buffer

			err := runDockerDemo(ctx, cfg, hang, 6, false, &stdout, log)
			if !ready || !errors.Is(err, test.want) || stdout.Len() != 0 {
				t.Fatalf("ready = %t, stdout = %q, error = %v, want %v", ready, &stdout, err, test.want)
			}
			if test.want == context.DeadlineExceeded && ctx.Err() != nil {
				t.Fatalf("the outer deadline expired; the exchange deadline should fire first: %v", err)
			}
			assertDockerContainerRemoved(t, docker, log.id)
		})
	}
}

func TestRunDockerDemoBrokenStderr(t *testing.T) {
	const childEnv = "OTSOOS_MCP_BROKEN_STDERR_CHILD"
	if os.Getenv(childEnv) == "1" {
		cfg := sandbox.DefaultConfig()
		cfg.Image = "otsoos/mcp-demo:local"
		command := sandbox.Command{Args: []string{"sh", "-c", "sleep 2; exec /usr/local/bin/mcp-demo serve"}}
		if err := runDockerDemo(context.Background(), cfg, command, 6, true, os.Stdout, os.Stderr); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("MCP_DOCKER_INTEGRATION") != "1" {
		t.Skip("requires Docker and the otsoos/mcp-demo:local image")
	}
	docker, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRunDockerDemoBrokenStderr$")
	cmd.Env = append(cmd.Environ(), childEnv+"=1")
	pipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(pipe).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "Контейнер MCP ") {
		t.Fatalf("no container id before closing stderr: %q (%v)", line, err)
	}
	log := newDockerTestLog(t, docker)
	_, _ = log.Write([]byte(line))
	_ = pipe.Close()
	err = cmd.Wait()
	assertDockerContainerRemoved(t, docker, log.id)
	if err == nil || ctx.Err() != nil {
		t.Fatalf("expected an interrupted command before the outer deadline, got %v", err)
	}
}

type dockerTestWriter func([]byte) (int, error)

func (w dockerTestWriter) Write(data []byte) (int, error) { return w(data) }

type dockerTestLog struct {
	bytes.Buffer
	id       string
	onCreate func(string)
	onReady  func()
}

func (log *dockerTestLog) Write(data []byte) (int, error) {
	line := string(data)
	if id, ok := strings.CutPrefix(line, "Контейнер MCP "); ok && log.id == "" {
		log.id = strings.TrimSpace(id)
		log.onCreate(log.id)
	}
	if strings.HasPrefix(line, "Согласовали MCP ") && log.onReady != nil {
		log.onReady()
	}
	return log.Buffer.Write(data)
}

func newDockerTestLog(t *testing.T, docker *client.Client) *dockerTestLog {
	t.Helper()
	return &dockerTestLog{onCreate: func(id string) {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := docker.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
				t.Errorf("test cleanup for %s: %v", id, err)
			}
		})
	}}
}

func checkDockerIsolation(t *testing.T, docker *client.Client, id, image string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	inspect, err := docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		t.Errorf("inspect running container %s: %v", id, err)
		return
	}
	info := inspect.Container
	if info.Config == nil || info.Config.User != "10001:10001" || info.Config.Image != image {
		t.Errorf("unexpected container config: %+v", info.Config)
	}
	host := info.HostConfig
	if host == nil || !host.ReadonlyRootfs || host.NetworkMode != "none" ||
		host.Tmpfs["/workspace"] == "" || host.Tmpfs["/tmp"] == "" ||
		len(host.Binds) != 0 || len(host.Mounts) != 0 {
		t.Errorf("unexpected sandbox configuration: %+v", host)
	}
}

func assertDockerContainerRemoved(t *testing.T, docker *client.Client, id string) {
	t.Helper()
	if id == "" {
		t.Fatal("missing sandbox container ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Fatalf("inspect %s returned %v, want Docker NotFound", id, err)
	}
}
