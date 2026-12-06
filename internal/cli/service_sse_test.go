package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestServiceSSEStreamsBeforeCompletion(t *testing.T) {
	waiting := newServiceSSEObservedOutput("Агент отвечает…")
	out := newServiceSSEObservedOutput("Первая часть")
	runServiceSSE(t, "Первый запрос\n/exit\n", out, waiting,
		serviceSSEStep{"POST /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
			checkServicePost(t, r, "Первый запрос", "")
			writeServiceJSON(w, http.StatusAccepted, `{"task_id":"task_42","job_id":"job/100","status":"queued"}`)
		}},
		serviceSSEStep{"GET /v1/jobs/job%2F100/events", func(w http.ResponseWriter, r *http.Request) {
			startServiceSSE(t, w, r)
			writeServiceSSE(t, w, "\ufeff: heartbeat\r\nevent: snapshot\r\ndata: {\"job_id\":\"job/100\",\r\ndata:  \"status\":\"running\",\"text\":\"\"}\r\n\r\n")
			select {
			case <-waiting.seen:
			case <-r.Context().Done():
				t.Error("CLI never showed that it was waiting for text")
				return
			}
			writeServiceSSE(t, w, "event: delta\ndata: {\"text\":\"Первая часть\"}\n\n")
			select {
			case <-out.seen:
			case <-r.Context().Done():
				t.Error("CLI never printed the first delta while the job was running")
				return
			}
			writeServiceSSE(t, w, "event: delta\ndata: {\"text\":\", вторая часть.\"}\n\nevent: done\ndata: {\"job_id\":\"job/100\",\"status\":\"succeeded\"}\n\n")
		}},
	)
	if got, want := out.buffer.String(), "Первая часть, вторая часть.\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestServiceSSEResumeShowsSnapshotOnce(t *testing.T) {
	tests := []struct {
		name   string
		stream string
	}{
		{
			name: "snapshot and subsequent delta",
			stream: `event: snapshot
data: {"job_id":"job_active","status":"running","text":"После обеда"}

event: delta
data: {"text":" две встречи."}

event: done
data: {"job_id":"job_active","status":"succeeded"}

`,
		},
		{
			name: "job finished after history read",
			stream: `event: snapshot
data: {"job_id":"job_active","status":"succeeded","text":"После обеда две встречи."}

event: done
data: {"job_id":"job_active","status":"succeeded"}

`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var out, diagnostics bytes.Buffer
			runServiceSSE(t, "/resume\n1\n/exit\n", &out, &diagnostics,
				serviceSSEStep{"GET /v1/tasks", func(w http.ResponseWriter, _ *http.Request) {
					writeServiceJSON(w, http.StatusOK, `{"tasks":[{"task_id":"task_42","title":"Задача из Telegram","updated_at":"2026-12-06T13:02:00Z"}]}`)
				}},
				serviceSSEStep{"GET /v1/tasks/task_42", func(w http.ResponseWriter, _ *http.Request) {
					writeServiceJSON(w, http.StatusOK, `{
  "task_id":"task_42","title":"Задача из Telegram","updated_at":"2026-12-06T13:02:00Z","active_job_id":"job_active",
  "turns":[
    {"job_id":"job_first","user_text":"А утром?","status":"succeeded","answer":"Утром одна встреча.","error":null},
    {"job_id":"job_active","user_text":"А после обеда?","status":"running","answer":null,"error":null}
  ]
}`)
				}},
				serviceSSEStep{"GET /v1/jobs/job_active/events", func(w http.ResponseWriter, r *http.Request) {
					startServiceSSE(t, w, r)
					writeServiceSSE(t, w, test.stream)
				}},
			)
			if got, want := out.String(), "Вы > А утром?\nАгент > Утром одна встреча.\nВы > А после обеда?\nПосле обеда две встречи.\n"; got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			if strings.Contains(diagnostics.String(), "Ошибка") {
				t.Errorf("unexpected diagnostics: %q", diagnostics.String())
			}
		})
	}
}

func TestServiceSSEKeepsPartialTextOnError(t *testing.T) {
	tests := []struct {
		name       string
		terminal   string
		wantInDiag string
	}{
		{name: "connection closes before terminal event", wantInDiag: "поток"},
		{
			name: "agent reports an error",
			terminal: `event: error
data: {"job_id":"job_first","status":"failed","error":{"code":"model_unavailable","message":"Модель недоступна"}}

`,
			wantInDiag: "Модель недоступна (model_unavailable)",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var out, diagnostics bytes.Buffer
			runServiceSSE(t, "Первый запрос\nУточни\n/exit\n", &out, &diagnostics,
				serviceSSEStep{"POST /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
					checkServicePost(t, r, "Первый запрос", "")
					writeServiceJSON(w, http.StatusAccepted, `{"task_id":"task_42","job_id":"job_first","status":"queued"}`)
				}},
				serviceSSEStep{"GET /v1/jobs/job_first/events", func(w http.ResponseWriter, r *http.Request) {
					startServiceSSE(t, w, r)
					writeServiceSSE(t, w, `event: snapshot
data: {"job_id":"job_first","status":"running","text":"Начало"}

event: delta
data: {"text":" ответа"}

`+test.terminal)
				}},
				serviceSSEStep{"POST /v1/jobs", func(w http.ResponseWriter, r *http.Request) {
					checkServicePost(t, r, "Уточни", "task_42")
					writeServiceJSON(w, http.StatusAccepted, `{"task_id":"task_42","job_id":"job_next","status":"queued"}`)
				}},
				serviceSSEStep{"GET /v1/jobs/job_next/events", func(w http.ResponseWriter, r *http.Request) {
					startServiceSSE(t, w, r)
					writeServiceSSE(t, w, `event: snapshot
data: {"job_id":"job_next","status":"succeeded","text":"Ответ на уточнение."}

event: done
data: {"job_id":"job_next","status":"succeeded"}

`)
				}},
			)
			if got, want := out.String(), "Начало ответа\nОтвет на уточнение.\n"; got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			if got := diagnostics.String(); !strings.Contains(got, "Ошибка запроса:") || !strings.Contains(got, test.wantInDiag) {
				t.Errorf("diagnostics did not report %q as a request error: %q", test.wantInDiag, got)
			}
		})
	}
}

type serviceSSEStep struct {
	request string
	serve   http.HandlerFunc
}

func runServiceSSE(t *testing.T, input string, out, diagnostics io.Writer, steps ...serviceSSEStep) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkServiceAuth(t, r)
		index := int(requests.Add(1)) - 1
		request := r.Method + " " + r.URL.RequestURI()
		if index >= len(steps) {
			t.Errorf("unexpected extra request %s", request)
			http.NotFound(w, r)
			return
		}
		if step := steps[index]; request != step.request {
			t.Errorf("request %d = %s, want %s", index+1, request, step.request)
			http.NotFound(w, r)
		} else {
			step.serve(w, r)
		}
	}))
	defer server.Close()
	service, err := NewService(server.URL, "test-service-token")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := RunWithResume(ctx, strings.NewReader(input), out, diagnostics, service); err != nil {
		t.Fatal(err)
	}
	if got := int(requests.Load()); got != len(steps) {
		t.Errorf("received %d HTTP requests, want %d", got, len(steps))
	}
}

func startServiceSSE(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("Accept"); got != "text/event-stream" {
		t.Errorf("SSE Accept = %q, want text/event-stream", got)
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
}

func writeServiceSSE(t *testing.T, w http.ResponseWriter, wire string) {
	t.Helper()
	if _, err := io.WriteString(w, wire); err != nil {
		t.Errorf("write SSE data: %v", err)
		return
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		t.Errorf("flush SSE data: %v", err)
	}
}

type serviceSSEObservedOutput struct {
	buffer bytes.Buffer
	want   string
	seen   chan struct{}
	closed bool
}

func newServiceSSEObservedOutput(want string) *serviceSSEObservedOutput {
	return &serviceSSEObservedOutput{want: want, seen: make(chan struct{})}
}

func (out *serviceSSEObservedOutput) Write(p []byte) (int, error) {
	n, err := out.buffer.Write(p)
	if !out.closed && strings.Contains(out.buffer.String(), out.want) {
		close(out.seen)
		out.closed = true
	}
	return n, err
}
func TestServiceSSEBoundsErrorBodyRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush HTTP headers: %v", err)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	service, err := NewService(server.URL, "test-service-token")
	if err != nil {
		t.Fatal(err)
	}
	service.client.Timeout = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err = service.WatchJob(ctx, "job_1", ReplyOutput{Text: func(text string) error {
		t.Errorf("unexpected output %q", text)
		return nil
	}})
	if ctx.Err() != nil || err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("expected HTTP 503 before parent context expired; got %v (context %v)", err, ctx.Err())
	}
}
