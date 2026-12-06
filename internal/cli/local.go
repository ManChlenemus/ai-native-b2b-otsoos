package cli

import (
	"context"
	"errors"
	"time"

	"otsoos/internal/agent"
)

type Runner interface {
	Run(context.Context, []agent.Message) ([]agent.Message, error)
}

func NewLocal(runner Runner) SendFunc {
	var history []agent.Message
	return func(ctx context.Context, text string, emit Emit) error {
		turnCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()

		history = withoutIncompleteToolCalls(history)
		input := append(history, agent.Message{Role: "user", Content: text})
		messages, err := runner.Run(turnCtx, input)
		if messages != nil {
			history = messages
		}
		if err != nil {
			return err
		}
		if len(messages) == 0 {
			return errors.New("агент не вернул ответ")
		}
		return emit(messages[len(messages)-1].Content)
	}
}

// Run can return after recording a tool call but before recording all its results.
func withoutIncompleteToolCalls(history []agent.Message) []agent.Message {
	index := len(history) - 1
	for index >= 0 && history[index].Role == "tool" {
		index--
	}
	if index < 0 || history[index].Role != "assistant" || len(history[index].ToolCalls) == 0 {
		return history
	}

	calls := history[index].ToolCalls
	results := history[index+1:]
	if len(calls) != len(results) {
		return history[:index]
	}
	for i, call := range calls {
		if results[i].ToolCallID != call.ID {
			return history[:index]
		}
	}
	return history
}
