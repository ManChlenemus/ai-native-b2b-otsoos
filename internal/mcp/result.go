package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"otsoos/internal/mcpdemo"
)

// FormatResult produces the same payload for the manual CLI and the chat agent.
func FormatResult(result mcpdemo.CallResult) (string, error) {
	if result.IsError {
		if text, ok := toolText(result.Content); ok && text != "" {
			return "", errors.New(text)
		}
		return "", fmt.Errorf("инструмент вернул isError: true: %s", result.Raw)
	}
	if result.StructuredContent != nil {
		return string(result.StructuredContent), nil
	}
	if text, ok := toolText(result.Content); ok {
		return text, nil
	}
	return string(result.Raw), nil
}

func toolText(content []json.RawMessage) (string, bool) {
	if len(content) == 0 {
		return "", false
	}
	var texts []string
	for _, raw := range content {
		var block struct {
			Type string  `json:"type"`
			Text *string `json:"text"`
		}
		if err := json.Unmarshal(raw, &block); err != nil || block.Type != "text" || block.Text == nil {
			return "", false
		}
		texts = append(texts, *block.Text)
	}
	return strings.Join(texts, "\n"), true
}
