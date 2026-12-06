package observability

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type Operation string

const (
	AgentRun  Operation = "agent.run"
	ModelCall Operation = "model.call"
	ToolCall  Operation = "tool.call"
	Turn      Operation = "turn.run"
	JobSubmit Operation = "job.submit"
	JobAccept Operation = "job.accept"
	JobRun    Operation = "job.run"
)

type ErrorCode string

const (
	Canceled               ErrorCode = "canceled"
	DeadlineExceeded       ErrorCode = "deadline_exceeded"
	AgentFailed            ErrorCode = "agent_failed"
	ToolUnknown            ErrorCode = "tool_unknown"
	ToolInvalidArguments   ErrorCode = "tool_invalid_arguments"
	ToolFailed             ErrorCode = "tool_failed"
	GatewayTransport       ErrorCode = "gateway_transport"
	GatewayHTTP            ErrorCode = "gateway_http"
	GatewayInvalidResponse ErrorCode = "gateway_invalid_response"
	GatewayLength          ErrorCode = "gateway_length"
	TurnFailed             ErrorCode = "turn_failed"
	JobSubmitFailed        ErrorCode = "job_submit_failed"
)

func ContextError(err error) ErrorCode {
	switch {
	case errors.Is(err, context.Canceled):
		return Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return DeadlineExceeded
	default:
		return ""
	}
}

type ModelKind string

const (
	ModelChat       ModelKind = "chat"
	ModelCompaction ModelKind = "compaction"
	ModelEmbedding  ModelKind = "embedding"
)

type UsageStatus string

const (
	UsageMissing UsageStatus = "missing"
	UsageInvalid UsageStatus = "invalid"
	UsagePartial UsageStatus = "partial"
	UsagePresent UsageStatus = "present"
)

type Usage struct {
	Status                                 UsageStatus
	InputTokens, OutputTokens, TotalTokens *int64
}

type Fields struct {
	Correlation Correlation
	ToolName    string
	ModelKind   ModelKind
	ModelRoute  string
	ModelCallID string
	LiteLLMID   string
	HTTPStatus  int
	Usage       Usage
}

type Result struct {
	Code   ErrorCode
	Fields Fields
}

// Correlation carries technical identifiers from trusted application boundaries.
type Correlation struct {
	RequestID string
	TaskID    string
	JobID     string
	Channel   string
}

type correlationKey struct{}

func WithCorrelation(ctx context.Context, fields Correlation) context.Context {
	return context.WithValue(ctx, correlationKey{}, fields.merge(correlationFromContext(ctx)))
}

// JobIDFromContext returns the trusted job ID if it is safe for propagation.
func JobIDFromContext(ctx context.Context) string {
	id := correlationFromContext(ctx).JobID
	if !safeIdentifier.MatchString(id) {
		return ""
	}
	return id
}

func correlationFromContext(ctx context.Context) Correlation {
	fields, _ := ctx.Value(correlationKey{}).(Correlation)
	return fields
}

func (c Correlation) merge(parent Correlation) Correlation {
	if c.RequestID == "" {
		c.RequestID = parent.RequestID
	}
	if c.TaskID == "" {
		c.TaskID = parent.TaskID
	}
	if c.JobID == "" {
		c.JobID = parent.JobID
	}
	if c.Channel == "" {
		c.Channel = parent.Channel
	}
	return c
}

type Recorder struct {
	Logger *slog.Logger
	Tracer trace.Tracer
}

// Start returns the operation context and a function to call once on completion.
// A nil recorder leaves the context and application behavior unchanged.
func (r *Recorder) Start(ctx context.Context, operation Operation) (context.Context, func(Result)) {
	if r == nil || r.Logger == nil && r.Tracer == nil {
		return ctx, func(Result) {}
	}
	kind := trace.SpanKindInternal
	switch operation {
	case ModelCall, JobSubmit:
		kind = trace.SpanKindClient
	case AgentRun, ToolCall, Turn, JobAccept, JobRun:
	default:
		return ctx, func(Result) {}
	}
	started := time.Now()
	var span trace.Span
	if r.Tracer != nil {
		if parent := trace.SpanContextFromContext(ctx); parent.TraceState().Len() != 0 {
			ctx = trace.ContextWithSpanContext(ctx, parent.WithTraceState(trace.TraceState{}))
		}
		ctx, span = r.Tracer.Start(ctx, string(operation), trace.WithSpanKind(kind))
	}
	return ctx, func(result Result) {
		attrs := []attribute.KeyValue{attribute.Float64("duration_ms", float64(time.Since(started))/float64(time.Millisecond))}
		code, outcome := classify(result.Code)
		attrs = append(attrs, attribute.String("outcome", outcome))
		if code != "" {
			attrs = append(attrs, attribute.String("error_code", string(code)))
		}
		corr := result.Fields.Correlation.merge(correlationFromContext(ctx))
		attrs = corr.attributes(attrs)
		switch operation {
		case ModelCall:
			attrs = result.Fields.modelAttributes(attrs)
		case ToolCall:
			if safeIdentifier.MatchString(result.Fields.ToolName) {
				attrs = append(attrs, attribute.String("tool_name", result.Fields.ToolName))
			}
		}
		if span != nil {
			span.SetAttributes(attrs...)
			if code != "" {
				span.SetStatus(codes.Error, "")
			}
			span.End()
		}
		if r.Logger != nil {
			r.log(ctx, operation, attrs)
		}
	}
}

func classify(code ErrorCode) (ErrorCode, string) {
	switch code {
	case "":
		return "", "ok"
	case Canceled:
		return code, "canceled"
	case DeadlineExceeded:
		return code, "timeout"
	case ToolUnknown, ToolInvalidArguments:
		return code, "rejected"
	case AgentFailed, ToolFailed, GatewayTransport, GatewayHTTP, GatewayInvalidResponse, GatewayLength, TurnFailed, JobSubmitFailed:
		return code, "error"
	default:
		return "internal_error", "error"
	}
}

func (r *Recorder) log(ctx context.Context, operation Operation, attrs []attribute.KeyValue) {
	fields := []slog.Attr{slog.String("event", string(operation))}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		fields = append(fields, slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	for _, field := range attrs {
		fields = append(fields, slog.Any(string(field.Key), field.Value.AsInterface()))
	}
	r.Logger.LogAttrs(ctx, slog.LevelInfo, string(operation), fields...)
}

var safeIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var safeRoute = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

func (c Correlation) attributes(attrs []attribute.KeyValue) []attribute.KeyValue {
	for _, id := range []attribute.KeyValue{
		attribute.String("request_id", c.RequestID), attribute.String("task_id", c.TaskID), attribute.String("job_id", c.JobID),
	} {
		if safeIdentifier.MatchString(id.Value.AsString()) {
			attrs = append(attrs, id)
		}
	}
	switch c.Channel {
	case "cli", "telegram":
		attrs = append(attrs, attribute.String("channel", c.Channel))
	}
	return attrs
}

func (f Fields) modelAttributes(attrs []attribute.KeyValue) []attribute.KeyValue {
	kind := f.ModelKind
	if kind != ModelCompaction && kind != ModelEmbedding {
		kind = ModelChat
	}
	attrs = append(attrs, attribute.String("model_kind", string(kind)))
	if safeRoute.MatchString(f.ModelRoute) {
		attrs = append(attrs, attribute.String("model_route", f.ModelRoute))
	}
	if validUUID(f.ModelCallID) {
		attrs = append(attrs, attribute.String("model_call_id", f.ModelCallID))
	}
	if validUUID(f.LiteLLMID) {
		attrs = append(attrs, attribute.String("litellm_call_id", f.LiteLLMID))
	}
	if f.HTTPStatus >= 100 && f.HTTPStatus <= 599 {
		attrs = append(attrs, attribute.Int("http_status", f.HTTPStatus))
	}
	switch f.Usage.Status {
	case UsageMissing, UsageInvalid, UsagePartial, UsagePresent:
		attrs = append(attrs, attribute.String("usage_status", string(f.Usage.Status)))
	}
	for _, count := range []struct {
		key   string
		value *int64
	}{
		{"input_tokens", f.Usage.InputTokens}, {"output_tokens", f.Usage.OutputTokens}, {"total_tokens", f.Usage.TotalTokens},
	} {
		if count.value != nil && *count.value >= 0 {
			attrs = append(attrs, attribute.Int64(count.key, *count.value))
		}
	}
	return attrs
}

func validUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil
}
