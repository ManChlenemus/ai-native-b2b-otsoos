package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"otsoos/internal/agent"
)

const (
	defaultRequestTimeout = 60 * time.Second
	maxResponseBytes      = 4 << 20
)

var ErrCompletionLength = errors.New("incomplete model response: length")

// HTTPError exposes a safe diagnostic without leaking provider request bodies.
type HTTPError struct {
	Status     int
	DailyLimit bool
	RetryAfter string
}

func (e *HTTPError) Error() string {
	if e.Status == 429 {
		if e.DailyLimit {
			return "Groq: исчерпан суточный лимит токенов. Повтори /retry после обновления лимита. История сохранена."
		}
		if e.RetryAfter != "" {
			return "Лимит запросов модели (HTTP 429). Повтори /retry позже; Retry-After: " + e.RetryAfter
		}
		return "Лимит запросов или токенов модели (HTTP 429). Подожди и введи /retry. История сохранена."
	}
	return fmt.Sprintf("gateway HTTP status %d", e.Status)
}

type Client struct {
	BaseURL             string
	APIKey              string
	Model               string
	HTTPClient          *http.Client
	MaxCompletionTokens int
}

func (c *Client) Complete(ctx context.Context, messages []agent.Message, tools []agent.Definition) (agent.Message, error) {
	var zero agent.Message
	if c.BaseURL == "" || c.Model == "" {
		return zero, fmt.Errorf("gateway URL and model route are required")
	}
	body, err := json.Marshal(struct {
		MaxCompletionTokens int                `json:"max_completion_tokens,omitempty"`
		Model               string             `json:"model"`
		Messages            []agent.Message    `json:"messages"`
		Tools               []agent.Definition `json:"tools,omitempty"`
	}{c.MaxCompletionTokens, c.Model, messages, tools})
	if err != nil {
		return zero, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return zero, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultRequestTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return zero, fmt.Errorf("gateway request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
		text := strings.ToLower(string(data))
		daily := strings.Contains(text, "tokens per day") || strings.Contains(text, "requests per day")
		return zero, &HTTPError{Status: resp.StatusCode, DailyLimit: daily, RetryAfter: resp.Header.Get("Retry-After")}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return zero, err
	}
	if len(data) > maxResponseBytes {
		return zero, fmt.Errorf("gateway response too large")
	}
	var result struct {
		Choices []struct {
			Message      agent.Message `json:"message"`
			FinishReason string        `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return zero, fmt.Errorf("decode gateway response: %w", err)
	}
	if len(result.Choices) != 1 {
		return zero, fmt.Errorf("expected one model choice, got %d", len(result.Choices))
	}
	choice := result.Choices[0]
	if choice.Message.Role != "assistant" {
		return zero, fmt.Errorf("expected assistant message")
	}
	if choice.FinishReason == "length" {
		return zero, ErrCompletionLength
	}
	if choice.FinishReason != "stop" && choice.FinishReason != "tool_calls" {
		return zero, fmt.Errorf("incomplete model response: %s", choice.FinishReason)
	}
	if (choice.FinishReason == "tool_calls") != (len(choice.Message.ToolCalls) > 0) {
		return zero, fmt.Errorf("inconsistent tool call response")
	}
	if len(choice.Message.ToolCalls) == 0 && strings.TrimSpace(choice.Message.Content) == "" {
		return zero, fmt.Errorf("empty model response")
	}
	return choice.Message, nil
}
