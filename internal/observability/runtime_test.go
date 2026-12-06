package observability

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuntimeDisabledByDefault(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTSOOS_OBSERVABILITY_LOGS", "")
	recorder, stop := NewRuntime(context.Background(), "test", io.Discard)
	defer stop()
	if recorder != nil {
		t.Fatal("observability must be opt-in for local commands")
	}
}

func TestRuntimeExportsSpansAndStops(t *testing.T) {
	requests := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		select {
		case requests <- r.URL.Path + " " + string(data):
		default:
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer server.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", server.URL)
	t.Setenv("OTSOOS_OBSERVABILITY_LOGS", "")
	recorder, stop := NewRuntime(context.Background(), "test-service", io.Discard)
	if recorder == nil || recorder.Tracer == nil {
		t.Fatal("configured trace exporter is missing")
	}
	_, span := recorder.Tracer.Start(context.Background(), "test-span")
	span.End()
	stop()
	select {
	case request := <-requests:
		if !strings.HasPrefix(request, "/v1/traces ") || !strings.Contains(request, "test-span") || !strings.Contains(request, "test-service") {
			t.Fatalf("unexpected OTLP request %q", request)
		}
	default:
		t.Fatal("shutdown did not flush the span")
	}
}

func TestRuntimeInvalidEndpointKeepsLogsWithoutLeakingConfiguration(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://user:private-marker@localhost")
	t.Setenv("OTSOOS_OBSERVABILITY_LOGS", "1")
	var diagnostics bytes.Buffer
	recorder, stop := NewRuntime(context.Background(), "test", &diagnostics)
	defer stop()
	if recorder == nil || recorder.Logger == nil || recorder.Tracer != nil {
		t.Fatal("invalid exporter must leave the structured logger available")
	}
	if strings.Contains(diagnostics.String(), "private-marker") || !strings.Contains(diagnostics.String(), "trace_export_unavailable") {
		t.Fatalf("expected safe diagnostic, got %s", diagnostics.String())
	}
}
