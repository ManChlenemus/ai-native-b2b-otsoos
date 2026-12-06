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

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"otsoos/internal/agent"
	"otsoos/internal/observability"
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
	Recorder            *observability.Recorder
	Kind                observability.ModelKind
}

func (c *Client) Complete(ctx context.Context, messages []agent.Message, tools []agent.Definition) (_ agent.Message, callErr error) {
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
	client := http.Client{Timeout: defaultRequestTimeout}
	if c.HTTPClient != nil {
		client = *c.HTTPClient
	}
	// The gateway endpoint is canonical. A redirect could replay the POST and
	// carry its correlation headers to another origin.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var telemetry observability.Result
	if c.Recorder != nil {
		modelCtx, finish := c.Recorder.Start(ctx, observability.ModelCall)
		telemetry.Fields.ModelKind = c.Kind
		telemetry.Fields.ModelRoute = c.Model
		telemetry.Fields.ModelCallID = uuid.NewString()
		defer func() {
			if code := observability.ContextError(callErr); code != "" {
				telemetry.Code = code
			} else if callErr != nil && telemetry.Code == "" {
				telemetry.Code = observability.GatewayInvalidResponse
			}
			finish(telemetry)
		}()
		setTelemetryHeaders(modelCtx, req.Header, telemetry.Fields.ModelCallID)
		req = req.WithContext(modelCtx)
	}
	resp, err := client.Do(req)
	if err != nil {
		telemetry.Code = observability.GatewayTransport
		return zero, fmt.Errorf("gateway request: %w", err)
	}
	defer resp.Body.Close()
	telemetry.Fields.HTTPStatus = resp.StatusCode
	telemetry.Fields.LiteLLMID = resp.Header.Get("X-Litellm-Call-Id")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		telemetry.Code = observability.GatewayHTTP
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
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return zero, fmt.Errorf("decode gateway response: %w", err)
	}
	if c.Recorder != nil {
		telemetry.Fields.Usage = parseUsage(result.Usage)
	}
	if len(result.Choices) != 1 {
		return zero, fmt.Errorf("expected one model choice, got %d", len(result.Choices))
	}
	choice := result.Choices[0]
	if choice.Message.Role != "assistant" {
		return zero, fmt.Errorf("expected assistant message")
	}
	if choice.FinishReason == "length" {
		telemetry.Code = observability.GatewayLength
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

func setTelemetryHeaders(ctx context.Context, headers http.Header, callID string) {
	metadata := struct {
		ModelCallID string `json:"model_call_id"`
		TraceID     string `json:"trace_id,omitempty"`
		JobID       string `json:"job_id,omitempty"`
	}{ModelCallID: callID, JobID: observability.JobIDFromContext(ctx)}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		metadata.TraceID = sc.TraceID().String()
		// Baggage and tracestate may contain caller data.
		parentOnly := trace.ContextWithSpanContext(ctx, sc.WithTraceState(trace.TraceState{}))
		propagation.TraceContext{}.Inject(parentOnly, propagation.HeaderCarrier(headers))
	}
	encoded, _ := json.Marshal(metadata)
	headers.Set("X-Litellm-Call-Id", callID)
	headers.Set("X-Litellm-Spend-Logs-Metadata", string(encoded))
}

func parseUsage(data json.RawMessage) observability.Usage {
	if len(data) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return observability.Usage{Status: observability.UsageMissing}
	}
	var tokens struct {
		Input  *int64 `json:"prompt_tokens"`
		Output *int64 `json:"completion_tokens"`
		Total  *int64 `json:"total_tokens"`
	}
	if err := json.Unmarshal(data, &tokens); err != nil {
		return observability.Usage{Status: observability.UsageInvalid}
	}
	for _, count := range []*int64{tokens.Input, tokens.Output, tokens.Total} {
		if count != nil && *count < 0 {
			return observability.Usage{Status: observability.UsageInvalid}
		}
	}
	status := observability.UsagePresent
	if tokens.Input == nil || tokens.Output == nil {
		status = observability.UsagePartial
	}
	return observability.Usage{Status: status, InputTokens: tokens.Input, OutputTokens: tokens.Output, TotalTokens: tokens.Total}
}
