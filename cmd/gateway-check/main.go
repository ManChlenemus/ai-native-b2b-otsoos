package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/gateway"
)

func main() {
	key := os.Getenv("LLM_GATEWAY_KEY")
	if key == "" {
		fmt.Fprintln(os.Stderr, "Set LLM_GATEWAY_KEY to a LiteLLM key")
		os.Exit(1)
	}
	baseURL := os.Getenv("LLM_GATEWAY_URL")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:4000/v1"
	}
	client := &gateway.Client{BaseURL: baseURL, APIKey: key, Model: "assistant"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tool := &challengeTool{}
	runner := agent.Agent{Model: client, Tools: []agent.Tool{tool}, MaxSteps: 3}
	history, err := runner.Run(ctx, []agent.Message{
		{Role: "system", Content: "Use the requested tool. After receiving its result, reply with only the returned value."},
		{Role: "user", Content: "Call get_challenge with no arguments, then return its result."},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if tool.calls != 1 || tool.value == "" || !strings.Contains(history[len(history)-1].Content, tool.value) {
		fmt.Fprintln(os.Stderr, "Check failed: expected one tool call and its generated value in the final answer")
		os.Exit(1)
	}
	fmt.Println("PASS: Go -> LiteLLM -> model -> Go tool -> model -> final answer")
}

type challengeTool struct {
	calls int
	value string
}

func (*challengeTool) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name:        "get_challenge",
		Description: "Generate a random value on the server. Call with no arguments.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	}}
}

func (t *challengeTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	if input == nil || len(input) != 0 {
		return "", fmt.Errorf("expected an empty arguments object")
	}
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	t.calls++
	t.value = hex.EncodeToString(value)
	return t.value, nil
}
