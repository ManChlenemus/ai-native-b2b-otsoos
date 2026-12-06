package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

const streamFinishTimeout = 2 * time.Second

// RunStream exchanges data with an attached command. The callback may use the
// streams until it returns and must return if they close. Stdout goes to the
// callback, while Result reports bounded stderr and the exec's exit status.
// The caller owns the sandbox and must close it after an interrupted exchange.
func (s *Session) RunStream(ctx context.Context, cmd Command, exchangeTimeout time.Duration, exchange func(stdout io.Reader, stdin io.Writer) error) (result Result, err error) {
	if len(cmd.Args) == 0 || cmd.Args[0] == "" {
		return Result{}, errors.New("command requires an executable")
	}
	if exchange == nil || exchangeTimeout <= 0 {
		return Result{}, errors.New("stream exchange requires a callback and a positive timeout")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	setupCtx, cancelSetup := context.WithTimeout(ctx, time.Duration(s.config.TimeoutSeconds)*time.Second)
	defer cancelSetup()
	process, err := s.docker.ExecCreate(setupCtx, s.id, client.ExecCreateOptions{
		Cmd: cmd.Args, AttachStdin: true, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return Result{}, fmt.Errorf("create stream exec: %w", err)
	}
	attach, err := s.docker.ExecAttach(setupCtx, process.ID, client.ExecAttachOptions{})
	cancelSetup()
	if err != nil {
		return Result{}, fmt.Errorf("attach stream exec: %w", err)
	}

	stdout, stdoutWriter := io.Pipe()
	closeStreams := sync.OnceFunc(func() {
		attach.Close()
		_ = stdout.Close()
		_ = stdoutWriter.Close()
	})
	stderr := limitedBuffer{limit: s.config.OutputBytes}
	outputDone := make(chan struct{})
	var outputErr error
	go func() {
		defer close(outputDone)
		_, outputErr = stdcopy.StdCopy(stdoutWriter, &stderr, attach.Reader)
		_ = stdoutWriter.CloseWithError(outputErr)
		if outputErr != nil {
			closeStreams()
		}
	}()
	defer func() {
		closeStreams()
		<-outputDone
		result.Stderr = stderr.String()
		result.Truncated = stderr.truncated
	}()

	exchangeDone := make(chan error, 1)
	exchangeCtx, cancelExchange := context.WithTimeout(ctx, exchangeTimeout)
	defer cancelExchange()
	go func() { exchangeDone <- exchange(stdout, attach.Conn) }()
	var exchangeErr error
	select {
	case exchangeErr = <-exchangeDone:
		if err := exchangeCtx.Err(); err != nil {
			return Result{}, err
		}
	case <-exchangeCtx.Done():
		closeStreams()
		<-exchangeDone
		return Result{}, exchangeCtx.Err()
	}
	cancelExchange()

	finishCtx, cancelFinish := context.WithTimeout(ctx, streamFinishTimeout)
	defer cancelFinish()
	stopFinish := context.AfterFunc(finishCtx, closeStreams)
	defer stopFinish()

	drained := make(chan struct{})
	go func() {
		defer close(drained)
		// The callback has returned, so this is now the only reader of stdout.
		_, _ = io.Copy(io.Discard, stdout)
	}()
	closeErr := closeStreamInput(attach.Conn)
	if closeErr != nil {
		closeStreams()
	}
	<-drained
	<-outputDone
	if err := finishCtx.Err(); err != nil {
		return Result{}, errors.Join(exchangeErr, err)
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close exec stdin: %w", closeErr)
	}
	if outputErr != nil {
		outputErr = fmt.Errorf("read exec output: %w", outputErr)
	}
	if err := errors.Join(closeErr, outputErr); err != nil {
		return Result{}, errors.Join(exchangeErr, err)
	}
	exitCode, err := s.waitStreamExit(finishCtx, process.ID)
	if err != nil {
		return Result{}, errors.Join(exchangeErr, err)
	}
	return Result{ExitCode: exitCode}, exchangeErr
}

func closeStreamInput(conn net.Conn) error {
	writer, ok := conn.(client.CloseWriter)
	if !ok {
		return errors.New("Docker exec connection does not support CloseWrite")
	}
	return writer.CloseWrite()
}

func (s *Session) waitStreamExit(ctx context.Context, execID string) (int, error) {
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	for {
		state, err := s.docker.ExecInspect(ctx, execID, client.ExecInspectOptions{})
		if err != nil {
			return 0, fmt.Errorf("inspect stream exec: %w", err)
		}
		if !state.Running {
			return state.ExitCode, nil
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}
