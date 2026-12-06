package main

import (
	"context"

	"errors"
	"flag"
	"fmt"

	"os"
	"os/signal"
	"strings"

	"otsoos/internal/agent"
	"otsoos/internal/gateway"
	"otsoos/internal/shelltool"
	"otsoos/sandbox"
)

type consoleModel struct {
	client      *gateway.Client
	singleRound bool
}

func (m consoleModel) Complete(ctx context.Context, history []agent.Message, tools []agent.Definition) (agent.Message, error) {
	for i := len(history) - 1; i >= 0 && history[i].Role == "tool"; i-- {
		msg := history[i]
		fmt.Fprintf(os.Stderr, "tool -> model [%s] %s\n", msg.ToolCallID, msg.Content)
	}
	fmt.Fprintln(os.Stderr, "Ожидание ответа модели через LiteLLM...")
	finalRound := m.singleRound && len(history) > 0 && history[len(history)-1].Role == "tool"
	if finalRound {
		history = append(append([]agent.Message(nil), history...), agent.Message{Role: "user", Content: "Answer the original question using the tool results above. Reply in plain text. If the results are insufficient, say so."})
		tools = nil
	}
	reply, err := m.client.Complete(ctx, history, tools)
	if err == nil && finalRound && (len(reply.ToolCalls) > 0 || strings.HasPrefix(strings.TrimSpace(reply.Content), "<tool_call>")) {
		return agent.Message{}, fmt.Errorf("модель повторно запросила инструмент вместо итогового ответа; результат выполненной команды указан выше в tool -> model")
	}
	for _, call := range reply.ToolCalls {
		fmt.Fprintf(os.Stderr, "model -> %s [%s] %s\n", call.Function.Name, call.ID, call.Function.Arguments)
	}
	return reply, err
}
func run(ctx context.Context, prompt, profile string, singleRound bool) (err error) {
	key := os.Getenv("LLM_GATEWAY_KEY")
	if key == "" {
		return fmt.Errorf("set LLM_GATEWAY_KEY for LiteLLM")
	}
	url := os.Getenv("LLM_GATEWAY_URL")
	if url == "" {
		url = "http://127.0.0.1:4000/v1"
	}
	cfg := sandbox.DefaultConfig()
	cfg.Profile = profile
	tool, err := shelltool.New(cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tool.Close(context.Background())) }()
	runner := agent.Agent{Model: consoleModel{client: &gateway.Client{BaseURL: url, APIKey: key, Model: "assistant"}, singleRound: singleRound}, Tools: []agent.Tool{tool}}
	history, err := runner.Run(ctx, []agent.Message{{Role: "system", Content: "Answer conversational questions directly. Use shell only when the task needs command execution or observations from the sandbox. Use the simplest sufficient command. Once the output answers the question, immediately give the user that answer. Run another command only if the task remains incomplete."}, {Role: "user", Content: prompt}})
	if err != nil {
		return err
	}
	fmt.Println(history[len(history)-1].Content)
	return nil
}
func main() {
	profile := flag.String("profile", "posix", "posix or powershell")
	singleRound := flag.Bool("single-round", false, "allow one round of tool calls, then request the final answer")
	flag.Parse()
	prompt := strings.Join(flag.Args(), " ")
	if prompt == "" {
		prompt = "Run hostname in the sandbox and tell me the exact value it returned."
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, prompt, *profile, *singleRound); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
