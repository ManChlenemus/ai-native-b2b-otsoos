package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
	"time"
)

type Result struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
	ExitCode  int    `json:"exit_code"`
}

func (s *Session) Run(ctx context.Context, script string) (Result, error) {
	return s.Execute(ctx, Command{Args: s.config.Shell.Command(script)})
}

// Command describes a process in the sandbox. Args[0] is the executable.
type Command struct {
	Args []string `json:"args"`
}

// Execute waits for the process and returns its captured output and exit status.
func (s *Session) Execute(ctx context.Context, cmd Command) (Result, error) {
	if len(cmd.Args) == 0 || cmd.Args[0] == "" {
		return Result{}, fmt.Errorf("command requires an executable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.config.TimeoutSeconds)*time.Second)
	defer cancel()
	defer func() {
		if ctx.Err() != nil {
			_ = s.Close(context.Background())
		}
	}()
	process, err := s.docker.ExecCreate(ctx, s.id, client.ExecCreateOptions{
		Cmd:          cmd.Args,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return Result{}, fmt.Errorf("create exec: %w", err)
	}

	stream, err := s.docker.ExecAttach(ctx, process.ID, client.ExecAttachOptions{})
	if err != nil {
		return Result{}, fmt.Errorf("attach exec: %w", err)
	}
	defer stream.Close()

	stop := context.AfterFunc(ctx, func() { stream.Close() })
	defer stop()
	stdout, stderr := limitedBuffer{limit: s.config.OutputBytes}, limitedBuffer{limit: s.config.OutputBytes}
	if _, err := stdcopy.StdCopy(&stdout, &stderr, stream.Reader); err != nil {
		return Result{}, fmt.Errorf("read exec output: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	state, err := s.docker.ExecInspect(ctx, process.ID, client.ExecInspectOptions{})
	if err != nil {
		return Result{}, fmt.Errorf("inspect exec: %w", err)
	}
	if state.Running {
		return Result{}, fmt.Errorf("exec output closed before process exited")
	}

	return Result{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: state.ExitCode, Truncated: stdout.truncated || stderr.truncated,
	}, nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := b.limit - b.Len(); n > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	_, err := b.Buffer.Write(p)
	return n, err
}
