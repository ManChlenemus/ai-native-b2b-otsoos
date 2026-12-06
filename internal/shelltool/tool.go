package shelltool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"otsoos/internal/agent"
	"otsoos/sandbox"
)

// Tool binds all calls to the sandbox opened for the current task.
type Tool struct {
	config  sandbox.Config
	session *sandbox.Session
}

func New(config sandbox.Config) (*Tool, error) {
	cfg, err := config.Resolve()
	if err != nil {
		return nil, err
	}
	return &Tool{config: cfg}, nil
}

func (t *Tool) Close(ctx context.Context) error {
	if t.session == nil {
		return nil
	}
	return t.session.Close(ctx)
}

func (t Tool) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name: "shell", Description: fmt.Sprintf("Execute a command with %s in the task's isolated Linux container. Each call starts in /workspace; files persist across calls.", t.config.Shell[0]),
		Parameters: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","minLength":1}},"required":["command"],"additionalProperties":false}`),
	}}
}

func (t *Tool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var request struct {
		Command string `json:"command"`
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return "", agent.InvalidToolArguments(err)
	}
	if strings.TrimSpace(request.Command) == "" {
		return "", agent.InvalidToolArguments(fmt.Errorf("command is required"))
	}
	if t.session == nil {
		session, err := sandbox.Create(ctx, t.config)
		if err != nil {
			return "", err
		}
		t.session = session
	}
	result, err := t.session.Run(ctx, request.Command)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(result)
	return string(data), err
}
