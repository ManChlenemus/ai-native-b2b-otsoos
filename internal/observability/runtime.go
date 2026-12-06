package observability

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func Enabled() bool {
	logsEnabled, _ := strconv.ParseBool(os.Getenv("OTSOOS_OBSERVABILITY_LOGS"))
	return logsEnabled || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != ""
}

// NewRuntime starts opt-in telemetry for a command. Stop it before exiting.
func NewRuntime(ctx context.Context, service string, diagnostics io.Writer) (*Recorder, func()) {
	if !Enabled() {
		return nil, func() {}
	}
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	baseEndpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	logger := slog.New(slog.NewJSONHandler(diagnostics, nil)).With("service", service)
	recorder := &Recorder{Logger: logger}
	if endpoint == "" && baseEndpoint == "" {
		return recorder, func() {}
	}
	if endpoint == "" {
		endpoint = strings.TrimRight(baseEndpoint, "/") + "/v1/traces"
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		logger.Warn("trace_export_unavailable", "error_code", "invalid_otlp_endpoint")
		return recorder, func() {}
	}
	initCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// The exporter may include raw environment values in internal diagnostics.
	// These commands publish only the safe diagnostics below.
	otel.SetLogger(logr.Discard())
	exporter, err := otlptracehttp.New(initCtx,
		otlptracehttp.WithEndpointURL(parsed.String()),
		otlptracehttp.WithTimeout(time.Second),
		otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false}),
	)
	if err != nil {
		logger.Warn("trace_export_unavailable", "error_code", "exporter_init_failed")
		return recorder, func() {}
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", service))),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
		sdktrace.WithBatcher(safeExporter{SpanExporter: exporter},
			sdktrace.WithMaxQueueSize(256),
			sdktrace.WithMaxExportBatchSize(64),
			sdktrace.WithBatchTimeout(250*time.Millisecond),
			sdktrace.WithExportTimeout(time.Second),
		),
	)
	recorder.Tracer = provider.Tracer("otsoos")
	return recorder, func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := provider.Shutdown(shutdownCtx); err != nil {
			logger.Warn("trace_export_unavailable", "error_code", "exporter_shutdown_failed")
		}
	}
}

// The SDK may log export errors. Keep collector response bodies out of those logs.
type safeExporter struct{ sdktrace.SpanExporter }

func (exporter safeExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if err := exporter.SpanExporter.ExportSpans(ctx, spans); err != nil {
		return errors.New("OTLP span export failed")
	}
	return nil
}
