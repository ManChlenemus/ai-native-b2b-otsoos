package demotool

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"otsoos/internal/agent"
)

type Challenge struct {
	calls int
	value string
}

func (*Challenge) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name:        "get_challenge",
		Description: "Generate a random value on the server. Call with no arguments.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	}}
}

func (t *Challenge) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(args, &input); err != nil {
		return "", agent.InvalidToolArguments(err)
	}
	if input == nil || len(input) != 0 {
		return "", agent.InvalidToolArguments(fmt.Errorf("expected an empty arguments object"))
	}
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	t.calls++
	t.value = hex.EncodeToString(value)
	return t.value, nil
}

func (t *Challenge) MatchesAnswer(answer string) bool {
	return t.calls == 1 && t.value != "" && strings.Contains(answer, t.value)
}
