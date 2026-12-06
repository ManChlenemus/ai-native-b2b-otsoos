package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/demotool"
	"otsoos/internal/gateway"
	"otsoos/internal/observability"
)

func main() {
	if err := run(); err != nil {
		if observability.Enabled() {
			fmt.Fprintln(os.Stderr, "Gateway check failed. See the structured events for details.")
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

func run() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	recorder, stop := observability.NewRuntime(ctx, "otsoos-gateway-check", os.Stderr)
	defer stop()
	ctx, finish := recorder.Start(ctx, observability.Turn)
	defer func() {
		code := observability.ContextError(err)
		if err != nil && code == "" {
			code = observability.TurnFailed
		}
		finish(observability.Result{Code: code})
	}()
	client, err := gateway.NewFromEnv()
	if err != nil {
		return err
	}
	client.Recorder = recorder
	tool := &demotool.Challenge{}
	runner := agent.Agent{Model: client, Tools: []agent.Tool{tool}, MaxSteps: 3, Recorder: recorder}
	history, err := runner.Run(ctx, []agent.Message{
		{Role: "system", Content: "Use the requested tool. After receiving its result, reply with only the returned value."},
		{Role: "user", Content: "Call get_challenge with no arguments, then return its result."},
	})
	if err != nil {
		return err
	}
	if !tool.MatchesAnswer(history[len(history)-1].Content) {
		return errors.New("check failed: expected one tool call and its generated value in the final answer")
	}
	fmt.Println("PASS: Go -> LiteLLM -> model -> Go tool -> model -> final answer")
	return nil
}
