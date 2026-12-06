package agent

import (
	"context"
	"encoding/json"
	"fmt"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Definition struct {
	Type     string             `json:"type"`
	Function FunctionDefinition `json:"function"`
}

type FunctionDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Tool interface {
	Definition() Definition
	Execute(context.Context, json.RawMessage) (string, error)
}

type Model interface {
	Complete(context.Context, []Message, []Definition) (Message, error)
}

const defaultMaxSteps = 10

type Agent struct {
	Model    Model
	Tools    []Tool
	MaxSteps int
	Record   func(Message) error
}

// Run appends to a private copy so callers retain ownership of their history.
func (a *Agent) Run(ctx context.Context, history []Message) ([]Message, error) {
	if a.Model == nil {
		return nil, fmt.Errorf("model is required")
	}
	limit := a.MaxSteps
	if limit <= 0 {
		limit = defaultMaxSteps
	}
	messages := append([]Message(nil), history...)
	registry := make(map[string]Tool)
	definitions := make([]Definition, 0, len(a.Tools))
	for _, tool := range a.Tools {
		d := tool.Definition()
		if d.Function.Name == "" {
			return messages, fmt.Errorf("empty tool name")
		}
		if _, exists := registry[d.Function.Name]; exists {
			return messages, fmt.Errorf("duplicate tool: %s", d.Function.Name)
		}
		registry[d.Function.Name] = tool
		definitions = append(definitions, d)
	}
	for range limit {
		if err := ctx.Err(); err != nil {
			return messages, err
		}
		reply, err := a.Model.Complete(ctx, messages, definitions)
		if err != nil {
			return messages, err
		}
		if reply.Role != "assistant" {
			return messages, fmt.Errorf("expected assistant message")
		}
		seen := make(map[string]bool)
		for _, call := range reply.ToolCalls {
			if call.ID == "" || seen[call.ID] || call.Type != "function" {
				return messages, fmt.Errorf("invalid tool call metadata")
			}
			seen[call.ID] = true
		}
		msg := reply
		if a.Record != nil {
			if err := a.Record(msg); err != nil {
				return messages, err
			}
		}
		messages = append(messages, msg)
		if len(reply.ToolCalls) == 0 {
			return messages, nil
		}
		for _, call := range reply.ToolCalls {
			if err := ctx.Err(); err != nil {
				return messages, err
			}
			var result string
			var toolErr error
			tool, ok := registry[call.Function.Name]
			if call.Function.Arguments == "" {
				call.Function.Arguments = "{}"
			}
			switch {
			case !ok:
				toolErr = fmt.Errorf("unknown tool: %s", call.Function.Name)
			case !json.Valid([]byte(call.Function.Arguments)):
				toolErr = fmt.Errorf("invalid JSON arguments")
			default:
				result, toolErr = tool.Execute(ctx, json.RawMessage(call.Function.Arguments))
			}
			payload := struct {
				Status string `json:"status"`
				Data   string `json:"data,omitempty"`
				Error  string `json:"error,omitempty"`
			}{Status: "ok", Data: result}
			if toolErr != nil {
				payload.Status = "error"
				payload.Data = ""
				payload.Error = toolErr.Error()
			}
			encoded, _ := json.Marshal(payload)
			msg := Message{Role: "tool", ToolCallID: call.ID, Content: string(encoded)}
			if a.Record != nil {
				if err := a.Record(msg); err != nil {
					return messages, err
				}
			}
			messages = append(messages, msg)
		}
	}
	return messages, fmt.Errorf("agent step limit reached: %d", limit)
}
