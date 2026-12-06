package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServiceRequiresHTTPSOutsideLoopback(t *testing.T) {
	if _, err := NewService("http://tasks.example.test:8080", "test-service-token"); err == nil {
		t.Fatal("HTTP service URL outside loopback accepted")
	}
	for _, url := range []string{
		"http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080", "https://tasks.example.test",
	} {
		if _, err := NewService(url, "test-service-token"); err != nil {
			t.Errorf("valid service URL %q rejected: %v", url, err)
		}
	}
}

func TestServiceResumesHistoryAndPollsJobs(t *testing.T) {
	steps := []struct {
		request string
		status  int
		body    string
	}{
		{"GET /v1/tasks", http.StatusOK, `{"tasks":[{"task_id":"task_telegram","title":"Диалог из Telegram","updated_at":"2026-12-06T13:02:00Z"}]}`},
		{"GET /v1/tasks/task_telegram", http.StatusOK, `{
			"task_id":"task_telegram","title":"Диалог из Telegram","updated_at":"2026-12-06T13:02:00Z",
			"active_job_id":"job_active",
			"turns":[
				{"job_id":"job_first","user_text":"Сообщение из Telegram","status":"succeeded","answer":"Первый ответ","error":null},
				{"job_id":"job_failed","user_text":"Повтори команду","status":"failed","answer":null,
					"error":{"code":"model_unavailable","message":"Модель недоступна"}},
				{"job_id":"job_active","user_text":"Подготовь сводку","status":"queued","answer":null,"error":null}
			]
		}`},
		{"GET /v1/jobs/job_active", http.StatusOK, `{"task_id":"task_telegram","job_id":"job_active","status":"queued","answer":null,"error":null}`},
		{"GET /v1/jobs/job_active", http.StatusOK, `{"task_id":"task_telegram","job_id":"job_active","status":"running","answer":null,"error":null}`},
		{"GET /v1/jobs/job_active", http.StatusOK, `{"task_id":"task_telegram","job_id":"job_active","status":"succeeded","answer":"Готовая сводка","error":null}`},
		{"POST /v1/jobs", http.StatusAccepted, `{"task_id":"task_telegram","job_id":"job_followup","status":"queued"}`},
		{"GET /v1/jobs/job_followup", http.StatusOK, `{"task_id":"task_telegram","job_id":"job_followup","status":"succeeded","answer":"Ответ на уточнение","error":null}`},
	}
	var mu sync.Mutex
	nextStep := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		request := r.Method + " " + r.URL.RequestURI()
		if nextStep >= len(steps) {
			t.Errorf("unexpected extra request %s", request)
			http.NotFound(w, r)
			return
		}
		step := steps[nextStep]
		nextStep++
		if request != step.request {
			t.Errorf("request %d = %s, want %s", nextStep, request, step.request)
			http.NotFound(w, r)
			return
		}
		checkServiceAuth(t, r)
		if r.Method == http.MethodPost {
			checkServicePost(t, r, "Уточни", "task_telegram")
		}
		writeServiceJSON(w, step.status, step.body)
	}))
	defer server.Close()

	service, err := NewPollingService(server.URL, "test-service-token")
	if err != nil {
		t.Fatal(err)
	}
	service.pollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out, diagnostics bytes.Buffer
	input := strings.NewReader("/resume\n1\nУточни\n/exit\n")
	if err := RunWithResume(ctx, input, &out, &diagnostics, service); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	if nextStep != len(steps) {
		t.Errorf("received %d requests, want %d", nextStep, len(steps))
	}
	mu.Unlock()
	for _, want := range []string{"1. Диалог из Telegram (2026-12-06 13:02:00 UTC)", "Ход в очереди"} {
		if !strings.Contains(diagnostics.String(), want) {
			t.Errorf("diagnostics missing %q: %q", want, diagnostics.String())
		}
	}
	if !strings.Contains(out.String()+diagnostics.String(), "Модель недоступна") {
		t.Errorf("failed turn error missing from stdout %q and diagnostics %q", out.String(), diagnostics.String())
	}
	remainingOutput := out.String()
	for _, want := range []string{
		"Вы > Сообщение из Telegram", "Агент > Первый ответ", "Вы > Повтори команду",
		"Вы > Подготовь сводку", "Готовая сводка", "Ответ на уточнение",
	} {
		_, rest, found := strings.Cut(remainingOutput, want)
		if !found || strings.Count(out.String(), want) != 1 {
			t.Errorf("stdout must show %q once in history order: %q", want, out.String())
			break
		}
		remainingOutput = rest
	}
}

func TestServiceRetriesLostSubmissionWithIdenticalBody(t *testing.T) {
	t.Run("deduplication returns the original job", func(t *testing.T) {
		testServiceLostSubmission(t, 1, false)
	})
	t.Run("second loss requires resuming history", func(t *testing.T) {
		testServiceLostSubmission(t, 2, false)
	})
	t.Run("accepted response body times out", func(t *testing.T) {
		testServiceLostSubmission(t, 1, true)
	})
}

func testServiceLostSubmission(t *testing.T, lostResponses int, stallBody bool) {
	t.Helper()
	var mu sync.Mutex
	var posts [][]byte
	polls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		checkServiceAuth(t, r)
		switch r.Method + " " + r.URL.RequestURI() {
		case "POST /v1/jobs":
			posts = append(posts, checkServicePost(t, r, "Первое сообщение", ""))
			if len(posts) <= lostResponses {
				if stallBody {
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(http.StatusAccepted)
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Errorf("flush accepted response: %v", err)
						return
					}
					select {
					case <-r.Context().Done():
					case <-time.After(2 * time.Second):
					}
					return
				}
				// Simulate a committed submission whose response never reached the CLI.
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Errorf("close connection before HTTP response: %v", err)
					http.Error(w, "could not drop connection", http.StatusInternalServerError)
					return
				}
				conn.Close()
				return
			}
			writeServiceJSON(w, http.StatusOK, `{"task_id":"task_new","job_id":"job_new","status":"running"}`)
		case "GET /v1/jobs/job_new":
			polls++
			writeServiceJSON(w, http.StatusOK, `{"task_id":"task_new","job_id":"job_new","status":"succeeded","answer":"Сохранённый ответ","error":null}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	service, err := NewPollingService(server.URL, "test-service-token")
	if err != nil {
		t.Fatal(err)
	}
	service.pollInterval = time.Millisecond
	if stallBody {
		service.client.Timeout = 250 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out strings.Builder
	taskID, err := service.SendTurn(ctx, "", "Первое сообщение", ReplyOutput{Text: func(text string) error {
		out.WriteString(text)
		return nil
	}})
	wantPolls := 1
	if lostResponses == 2 {
		wantPolls = 0
		if err == nil || !strings.Contains(err.Error(), "/resume") {
			t.Errorf("error = %v, want guidance to check history via /resume", err)
		}
		if taskID != "" || out.Len() != 0 {
			t.Errorf("unexpected task ID %q or output %q", taskID, out.String())
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		if taskID != "task_new" || out.String() != "Сохранённый ответ" {
			t.Errorf("task ID = %q, output = %q", taskID, out.String())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(posts) != 2 || !bytes.Equal(posts[0], posts[1]) {
		t.Errorf("want one retry with identical payload, got %q", posts)
	}
	if polls != wantPolls {
		t.Errorf("polled the accepted job %d times, want %d", polls, wantPolls)
	}
}

func checkServiceAuth(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer test-service-token" {
		t.Errorf("%s %s sent Authorization %q", r.Method, r.URL.Path, got)
	}
}

var serviceRequestUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func checkServicePost(t *testing.T, r *http.Request, wantText, wantTaskID string) []byte {
	t.Helper()
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read request: %v", err)
		return nil
	}
	var payload map[string]string
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Errorf("decode request %q: %v", body, err)
		return body
	}
	if payload["text"] != wantText {
		t.Errorf("text = %q, want %q", payload["text"], wantText)
	}
	if !serviceRequestUUID.MatchString(payload["request_id"]) {
		t.Errorf("request_id = %q, want UUID", payload["request_id"])
	}
	taskID, included := payload["task_id"]
	if taskID != wantTaskID || included != (wantTaskID != "") {
		t.Errorf("task_id = %q (present: %t), want %q", taskID, included, wantTaskID)
	}
	return body
}

func writeServiceJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, body)
}
