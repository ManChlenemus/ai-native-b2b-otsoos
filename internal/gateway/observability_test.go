package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"otsoos/internal/agent"
	"otsoos/internal/demotool"
	"otsoos/internal/gateway"
	"otsoos/internal/observability"
)

func TestAgentTraceThroughGateway(t *testing.T) {
	type requestTrace struct {
		span     trace.SpanContext
		callID   string
		metadata map[string]string
	}
	var requests []requestTrace
	var toolResult string
	const private = "private_conversation_marker"
	const upstreamID = "2f777b13-8809-4820-9e90-076246da64ad"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Baggage") != "" || r.Header.Get("Tracestate") != "" {
			t.Error("unexpected trace headers")
		}
		remote := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		var metadata map[string]string
		if err := json.Unmarshal([]byte(r.Header.Get("X-Litellm-Spend-Logs-Metadata")), &metadata); err != nil {
			t.Errorf("invalid spend metadata: %v", err)
		}
		requests = append(requests, requestTrace{
			span: trace.SpanContextFromContext(remote), callID: r.Header.Get("X-Litellm-Call-Id"), metadata: metadata,
		})
		w.Header().Set("X-Litellm-Call-Id", upstreamID)
		if len(requests) == 1 {
			fmt.Fprint(w, `{"model":"`+private+`","choices":[{"message":{"role":"assistant","tool_calls":[{"id":"`+private+`","type":"function","function":{"name":"get_challenge","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`)
			return
		}
		var request struct{ Messages []agent.Message }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 3 {
			t.Errorf("unexpected request history: %+v, %v", request.Messages, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var output struct{ Data string }
		if err := json.Unmarshal([]byte(request.Messages[2].Content), &output); err != nil || output.Data == "" {
			t.Errorf("missing challenge output: %v", err)
		}
		toolResult = output.Data
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}`, toolResult)
	}))
	defer server.Close()

	recorder, ended, logs := telemetry()
	bag, err := baggage.Parse("secret=" + private)
	if err != nil {
		t.Fatal(err)
	}
	state, err := trace.ParseTraceState("private=" + private)
	if err != nil {
		t.Fatal(err)
	}
	ctx := baggage.ContextWithBaggage(context.Background(), bag)
	ctx, parent := recorder.Tracer.Start(ctx, "external")
	defer parent.End()
	ctx = trace.ContextWithSpanContext(ctx, parent.SpanContext().WithTraceState(state))
	ctx = observability.WithCorrelation(ctx, observability.Correlation{RequestID: upstreamID, JobID: "job_100", Channel: "cli"})
	tool := &demotool.Challenge{}
	client := &gateway.Client{BaseURL: server.URL, APIKey: private, Model: "assistant", Recorder: recorder}
	runner := agent.Agent{Model: client, Tools: []agent.Tool{tool}, Recorder: recorder}
	history, err := runner.Run(ctx, []agent.Message{{Role: "user", Content: private}})
	if err != nil || len(history) != 4 || !tool.MatchesAnswer(history[3].Content) {
		t.Fatalf("unexpected turn result: %+v, %v", history, err)
	}
	spans, events := ended.Ended(), decodeEvents(t, logs)
	if len(spans) != 4 || len(events) != 4 || len(requests) != 2 {
		t.Fatalf("got %d spans, %d events and %d HTTP requests", len(spans), len(events), len(requests))
	}
	for i, name := range []string{"model.call", "tool.call", "model.call", "agent.run"} {
		if spans[i].Name() != name || events[i]["event"] != name || events[i]["outcome"] != "ok" {
			t.Errorf("unexpected operation %d: %s, %v", i, spans[i].Name(), events[i])
		}
		if spans[i].SpanContext().TraceID() != parent.SpanContext().TraceID() || events[i]["trace_id"] != parent.SpanContext().TraceID().String() || events[i]["request_id"] != upstreamID || events[i]["channel"] != "cli" {
			t.Errorf("operation %d lost correlation: %v", i, events[i])
		}
		wantParent := spans[3].SpanContext().SpanID()
		if i == 3 {
			wantParent = parent.SpanContext().SpanID()
		}
		if spans[i].Parent().SpanID() != wantParent {
			t.Errorf("unexpected parent for %s: %s", name, spans[i].Parent().SpanID())
		}
	}
	for i, j := range []int{0, 2} {
		request := requests[i]
		if request.span.TraceID() != spans[j].SpanContext().TraceID() || request.span.SpanID() != spans[j].SpanContext().SpanID() {
			t.Errorf("request %d did not propagate model span", i)
		}
		if request.callID != events[j]["model_call_id"] || request.metadata["model_call_id"] != request.callID || request.metadata["trace_id"] != request.span.TraceID().String() || request.metadata["job_id"] != "job_100" || len(request.metadata) != 3 {
			t.Errorf("unexpected request correlation: %+v", request)
		}
		if events[j]["litellm_call_id"] != upstreamID || events[j]["model_route"] != "assistant" || events[j]["http_status"] != float64(200) || events[j]["usage_status"] != "present" {
			t.Errorf("unexpected model attributes: %v", events[j])
		}
	}
	if events[0]["model_call_id"] == "" || events[0]["model_call_id"] == nil || events[0]["model_call_id"] == events[2]["model_call_id"] {
		t.Errorf("model attempts share an ID: %v", events)
	}
	if events[0]["input_tokens"] != float64(0) || events[2]["output_tokens"] != float64(2) || events[1]["tool_name"] != "get_challenge" {
		t.Errorf("missing tool or token fields: %v", events)
	}
	assertNoTelemetryPayload(t, logs, spans, private, toolResult)
}

func TestGatewayTelemetryHeadersAreOptIn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range []string{"Traceparent", "X-Litellm-Call-Id", "X-Litellm-Spend-Logs-Metadata"} {
			if r.Header.Get(name) != "" {
				t.Errorf("unexpected header with telemetry disabled: %s", name)
			}
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	recorder, _, _ := telemetry()
	ctx, parent := recorder.Tracer.Start(context.Background(), "parent")
	defer parent.End()
	client := gateway.Client{BaseURL: server.URL, Model: "assistant"}
	if _, err := client.Complete(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayDoesNotFollowRedirects(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"redirected"},"finish_reason":"stop"}]}`)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	client := gateway.Client{BaseURL: server.URL, Model: "assistant"}
	if _, err := client.Complete(context.Background(), nil, nil); err == nil || err.Error() != "gateway HTTP status 307" {
		t.Errorf("unexpected default gateway result: %v", err)
	}
	recorder, spans, logs := telemetry()
	policyUsed := errors.New("original redirect policy")
	client.Recorder = recorder
	client.HTTPClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return policyUsed }}
	if _, err := client.Complete(context.Background(), nil, nil); err == nil || err.Error() != "gateway HTTP status 307" {
		t.Errorf("unexpected instrumented gateway result: %v", err)
	}
	if got := redirected.Load(); got != 0 {
		t.Errorf("redirect target received %d requests", got)
	}
	if err := client.HTTPClient.CheckRedirect(nil, nil); err != policyUsed {
		t.Errorf("gateway changed the caller's HTTP client: %v", err)
	}
	events := decodeEvents(t, logs)
	if len(spans.Ended()) != 1 || len(events) != 1 || events[0]["http_status"] != float64(307) || events[0]["error_code"] != "gateway_http" {
		t.Errorf("unexpected redirect telemetry: %v", events)
	}
}

func TestChallengeRejectedArgumentsKeepToolErrorAndSuccessfulRun(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"get_challenge","arguments":"{\"unexpected\":1}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	recorder, spans, logs := telemetry()
	client := &gateway.Client{BaseURL: server.URL, Model: "assistant"}
	runner := agent.Agent{Model: client, Tools: []agent.Tool{&demotool.Challenge{}}, Recorder: recorder}
	history, err := runner.Run(context.Background(), nil)
	if err != nil || len(history) != 3 || history[1].Content != `{"status":"error","error":"expected an empty arguments object"}` || history[2].Content != "recovered" {
		t.Fatalf("unexpected run or tool history: %+v, %v", history, err)
	}
	events := decodeEvents(t, logs)
	if len(events) != 2 || events[0]["error_code"] != "tool_invalid_arguments" || events[0]["outcome"] != "rejected" || events[1]["outcome"] != "ok" {
		t.Errorf("unexpected validation outcomes: %v", events)
	}
	assertNoTelemetryPayload(t, logs, spans.Ended(), "expected an empty arguments object")
}

func TestGatewayDoesNotCountRequestsRejectedBeforeHTTP(t *testing.T) {
	recorder, ended, logs := telemetry()
	client := gateway.Client{BaseURL: "http://bad host", Model: "assistant", Recorder: recorder}
	if _, err := client.Complete(context.Background(), nil, nil); err == nil {
		t.Fatal("invalid gateway URL must fail request creation")
	}
	if len(ended.Ended()) != 0 || logs.Len() != 0 {
		t.Fatal("request creation failure emitted a model attempt")
	}
}

func TestGatewayTelemetryForHTTPErrorAndOptionalUsage(t *testing.T) {
	const private = "private_upstream_marker"
	for _, tc := range []struct {
		name, payload, outcome, code, usage string
		status                              int
	}{
		{"HTTP error", private, "error", "gateway_http", "", 429},
		{"untrusted finish reason", `{"choices":[{"message":{"role":"assistant","content":"` + private + `"},"finish_reason":"` + private + `"}]}`, "error", "gateway_invalid_response", "missing", 200},
		{"missing usage", ``, "ok", "", "missing", 200},
		{"null usage", `,"usage":null`, "ok", "", "missing", 200},
		{"malformed usage", `,"usage":{"prompt_tokens":"` + private + `","completion_tokens":3}`, "ok", "", "invalid", 200},
		{"negative usage", `,"usage":{"prompt_tokens":-1,"completion_tokens":3}`, "ok", "", "invalid", 200},
		{"partial usage", `,"usage":{"prompt_tokens":0}`, "ok", "", "partial", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Litellm-Call-Id", private)
				w.WriteHeader(tc.status)
				if tc.code != "" {
					fmt.Fprint(w, tc.payload)
					return
				}
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]`+tc.payload+`}`)
			}))
			defer server.Close()
			recorder, ended, logs := telemetry()
			client := gateway.Client{BaseURL: server.URL, Model: "assistant", Recorder: recorder, Kind: observability.ModelCompaction}
			message, err := client.Complete(context.Background(), nil, nil)
			if tc.code == "" && (err != nil || message.Content != "done") || tc.code != "" && err == nil {
				t.Fatalf("unexpected completion: %+v, %v", message, err)
			}
			spans, events := ended.Ended(), decodeEvents(t, logs)
			if len(spans) != 1 || len(events) != 1 {
				t.Fatalf("expected one model operation, got %d spans and %d events", len(spans), len(events))
			}
			fields := events[0]
			if fields["http_status"] != float64(tc.status) || fields["outcome"] != tc.outcome || fields["model_kind"] != "compaction" || fields["litellm_call_id"] != nil {
				t.Errorf("unexpected HTTP telemetry: %v", fields)
			}
			if code, _ := fields["error_code"].(string); code != tc.code {
				t.Errorf("got error_code %q, want %q", code, tc.code)
			}
			if usage, _ := fields["usage_status"].(string); usage != tc.usage {
				t.Errorf("got usage_status %q, want %q", usage, tc.usage)
			}
			if tc.usage == "partial" && fields["input_tokens"] != float64(0) || tc.usage != "partial" && fields["input_tokens"] != nil || fields["output_tokens"] != nil {
				t.Errorf("unexpected token count presence: %v", fields)
			}
			if (spans[0].Status().Code == codes.Error) != (tc.code != "") {
				t.Errorf("unexpected span status: %v", spans[0].Status())
			}
			assertNoTelemetryPayload(t, logs, spans, private)
		})
	}
}

func telemetry() (*observability.Recorder, *tracetest.SpanRecorder, *bytes.Buffer) {
	var logs bytes.Buffer
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	return &observability.Recorder{Tracer: provider.Tracer("test"), Logger: slog.New(slog.NewJSONHandler(&logs, nil))}, spans, &logs
}

func decodeEvents(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	var results []map[string]any
	for decoder.More() {
		var event map[string]any
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		results = append(results, event)
	}
	return results
}

func assertNoTelemetryPayload(t *testing.T, logs *bytes.Buffer, spans []sdktrace.ReadOnlySpan, markers ...string) {
	t.Helper()
	for _, marker := range markers {
		if strings.Contains(logs.String(), marker) {
			t.Errorf("payload present in JSON logs: %q", marker)
		}
		for _, span := range spans {
			data := fmt.Sprint(span.Name(), span.Attributes(), span.Events(), span.Status(), span.SpanContext().TraceState(), span.Parent().TraceState())
			if strings.Contains(data, marker) {
				t.Errorf("payload present in span %s: %q", span.Name(), marker)
			}
		}
	}
}
