// Package commandloop connects a command channel to a running sandbox.
package commandloop

import (
	"context"
	"errors"
	"io"
	"ai-native-b2b/sandbox"
)

type Channel interface {
	Receive(context.Context) (string, error)
	Send(context.Context, sandbox.Result) error
}
type Runner interface {
	Run(context.Context, string) (sandbox.Result, error)
}

// Serve processes commands in order until the channel returns io.EOF.
func Serve(ctx context.Context, runner Runner, channel Channel) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		script, err := channel.Receive(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		result, err := runner.Run(ctx, script)
		if err != nil {
			return err
		}
		if err := channel.Send(ctx, result); err != nil {
			return err
		}
	}
}
