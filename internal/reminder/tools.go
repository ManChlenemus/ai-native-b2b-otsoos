package reminder

import (
	"context"
	"encoding/json"
	"errors"
	"otsoos/internal/agent"
	"strings"
	"time"
)

type tool struct {
	store  *Store
	owner  int64
	action string
}

func Tools(store *Store, owner int64) []agent.Tool {
	return []agent.Tool{tool{store, owner, "create_reminder"}, tool{store, owner, "list_reminders"}, tool{store, owner, "cancel_reminder"}}
}
func (t tool) Definition() agent.Definition {
	description := "List this user's scheduled reminders and their IDs."
	schema := `{"type":"object","properties":{},"additionalProperties":false}`
	if t.action == "create_reminder" {
		description = "Schedule a Telegram reminder for the current user. Use after_seconds for relative delays, or at in RFC3339 with explicit offset for an exact time (never both). timezone is an IANA zone, e.g. Europe/Moscow. repeat is once, daily, or weekly at the same local time. Ask for clarification if time or timezone is ambiguous. Only confirm success after this tool succeeds."
		schema = `{"type":"object","properties":{"text":{"type":"string"},"at":{"type":"string"},"after_seconds":{"type":"integer","minimum":1},"timezone":{"type":"string"},"repeat":{"type":"string","enum":["once","daily","weekly"]}},"required":["text","timezone"],"additionalProperties":false}`
	} else if t.action == "cancel_reminder" {
		description = "Cancel this user's reminder by its ID from list_reminders."
		schema = `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`
	}
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{Name: t.action, Description: description, Parameters: json.RawMessage(schema)}}
}
func (t tool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Text   string `json:"text"`
		At     string `json:"at"`
		After  int64  `json:"after_seconds"`
		Zone   string `json:"timezone"`
		Repeat string `json:"repeat"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	var result any
	switch t.action {
	case "create_reminder":
		var at time.Time
		var err error
		if input.At != "" {
			if input.After != 0 {
				return "", errors.New("choose at or after_seconds")
			}
			at, err = time.Parse(time.RFC3339, input.At)
			if err != nil {
				return "", err
			}
		} else {
			if input.After <= 0 || input.After > 315360000 {
				return "", errors.New("after_seconds must be between 1 and 315360000")
			}
			at = time.Now().Add(time.Duration(input.After) * time.Second)
		}
		result, err = t.store.Create(ctx, t.owner, strings.TrimSpace(input.Text), at, input.Zone, input.Repeat)
		if err != nil {
			return "", err
		}
	case "list_reminders":
		var err error
		result, err = t.store.List(ctx, t.owner)
		if err != nil {
			return "", err
		}
	case "cancel_reminder":
		if err := t.store.Cancel(ctx, t.owner, input.ID); err != nil {
			return "", err
		}
		result = map[string]string{"status": "cancelled"}
	}
	data, err := json.Marshal(result)
	return string(data), err
}
