package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/demotool"
	"otsoos/internal/gateway"
)

func main() {
	client, err := gateway.NewFromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tool := &demotool.Challenge{}
	runner := agent.Agent{Model: client, Tools: []agent.Tool{tool}, MaxSteps: 3}
	history, err := runner.Run(ctx, []agent.Message{
		{Role: "system", Content: "Use the requested tool. After receiving its result, reply with only the returned value."},
		{Role: "user", Content: "Call get_challenge with no arguments, then return its result."},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if !tool.MatchesAnswer(history[len(history)-1].Content) {
		fmt.Fprintln(os.Stderr, "Check failed: expected one tool call and its generated value in the final answer")
		os.Exit(1)
	}
	fmt.Println("PASS: Go -> LiteLLM -> model -> Go tool -> model -> final answer")
}
