package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"otsoos/internal/observability"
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

type invalidToolArguments struct{ error }

func (e invalidToolArguments) Unwrap() error { return e.error }

// InvalidToolArguments marks a tool's validation failure and preserves the
// original error text for the model.
func InvalidToolArguments(err error) error {
	return invalidToolArguments{err}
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
	Recorder *observability.Recorder
}

// Run appends to a private copy so callers retain ownership of their history.
func (a *Agent) Run(ctx context.Context, history []Message) (_ []Message, runErr error) {
	ctx, finish := a.Recorder.Start(ctx, observability.AgentRun)
	defer func() {
		code := observability.ContextError(runErr)
		if runErr != nil && code == "" {
			code = observability.AgentFailed
		}
		finish(observability.Result{Code: code})
	}()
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
			var telemetry observability.Result
			tool, ok := registry[call.Function.Name]
			toolCtx, finishTool := a.Recorder.Start(ctx, observability.ToolCall)
			if ok {
				telemetry.Fields.ToolName = call.Function.Name
			}
			if call.Function.Arguments == "" {
				call.Function.Arguments = "{}"
			}
			switch {
			case !ok:
				toolErr = fmt.Errorf("unknown tool: %s", call.Function.Name)
				telemetry.Code = observability.ToolUnknown
			case !json.Valid([]byte(call.Function.Arguments)):
				toolErr = fmt.Errorf("invalid JSON arguments")
				telemetry.Code = observability.ToolInvalidArguments
			default:
				result, toolErr = tool.Execute(toolCtx, json.RawMessage(call.Function.Arguments))
				telemetry.Code = toolErrorCode(toolCtx, toolErr)
			}
			finishTool(telemetry)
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

func toolErrorCode(ctx context.Context, err error) observability.ErrorCode {
	if err == nil {
		return ""
	}
	if code := observability.ContextError(err); code != "" {
		return code
	}
	if code := observability.ContextError(ctx.Err()); code != "" {
		return code
	}
	var invalid invalidToolArguments
	if errors.As(err, &invalid) {
		return observability.ToolInvalidArguments
	}
	return observability.ToolFailed
}
