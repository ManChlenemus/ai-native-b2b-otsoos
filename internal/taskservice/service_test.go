package taskservice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/cli"
	"otsoos/internal/gateway"
	"otsoos/internal/serviceauth"
	"otsoos/internal/telegram"
)

func request(t *testing.T, s *Service, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer test")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: HTTP %d: %s", method, path, w.Code, w.Body.String())
	}
	return w
}

func TestQueueRetryHistoryAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	started := make(chan struct{})
	release := make(chan struct{})
	s, err := New(path, "test", func(_ context.Context, m []agent.Message) (string, error) {
		close(started)
		<-release
		if m[len(m)-1].Content != "Первое" {
			t.Error(m)
		}
		return "Ответ", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	input := `{"request_id":"r1","text":"Первое"}`
	w := request(t, s, "POST", "/v1/jobs", input, 202)
	var first Job
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Status != "queued" {
		t.Fatal(first)
	}
	request(t, s, "POST", "/v1/jobs", input, 200)
	request(t, s, "POST", "/v1/jobs", `{"request_id":"r1","text":"Другое"}`, 409)
	request(t, s, "POST", "/v1/jobs", `{"request_id":"r2","task_id":"`+first.TaskID+`","text":"Второе"}`, 409)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start")
	}
	request(t, s, "GET", "/v1/jobs/"+first.JobID, "", 200)
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		w = request(t, s, "GET", "/v1/jobs/"+first.JobID, "", 200)
		var job Job
		_ = json.Unmarshal(w.Body.Bytes(), &job)
		if job.Status == "succeeded" {
			if job.Answer == nil || *job.Answer != "Ответ" {
				t.Fatal(job)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job not completed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	request(t, s, "GET", "/v1/tasks/"+first.TaskID, "", 200)
	s2, err := New(path, "test", func(context.Context, []agent.Message) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	w = request(t, s2, "GET", "/v1/jobs/"+first.JobID, "", 200)
	if !bytes.Contains(w.Body.Bytes(), []byte("Ответ")) {
		t.Fatal(w.Body.String())
	}
	unauthorized := httptest.NewRecorder()
	s2.ServeHTTP(unauthorized, httptest.NewRequest("GET", "/v1/tasks", nil))
	if unauthorized.Code != 401 {
		t.Fatal(unauthorized.Code)
	}
}

func TestCLIContract(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "state.json"), "test", func(context.Context, []agent.Message) (string, error) { return "Ответ", nil })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	client, err := cli.NewService(server.URL, "test")
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	id, err := client.SendTurn(ctx, "", "Привет", cli.ReplyOutput{Text: func(chunk string) error { _, e := text.WriteString(chunk); return e }})
	if err != nil || id == "" || text.String() != "Ответ" {
		t.Fatalf("id=%q text=%q err=%v", id, text.String(), err)
	}
	tasks, err := client.ListTasks(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].TaskID != id {
		t.Fatalf("tasks=%v err=%v", tasks, err)
	}
	history, err := client.OpenTask(ctx, id)
	if err != nil || len(history.Turns) != 1 || history.Turns[0].Answer != "Ответ" {
		t.Fatalf("history=%v err=%v", history, err)
	}
}

func TestQueuedJobSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := New(path, "test", func(context.Context, []agent.Message) (string, error) { return "unused", nil })
	if err != nil {
		t.Fatal(err)
	}
	w := request(t, s, "POST", "/v1/jobs", `{"request_id":"resume-1","text":"После рестарта"}`, 202)
	var queued Job
	if err := json.Unmarshal(w.Body.Bytes(), &queued); err != nil {
		t.Fatal(err)
	}
	s2, err := New(path, "test", func(_ context.Context, msg []agent.Message) (string, error) {
		if msg[len(msg)-1].Content != "После рестарта" {
			t.Error(msg)
		}
		return "Готово", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s2.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for {
		w = request(t, s2, "GET", "/v1/jobs/"+queued.JobID, "", 200)
		var job Job
		_ = json.Unmarshal(w.Body.Bytes(), &job)
		if job.Status == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queued job was lost")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLocalEngineUsesFileTools(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	calls := 0
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"write-1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"hello.txt\",\"content\":\"ok\"}"}}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"saved"}}]}`))
	}))
	defer modelServer.Close()
	service, err := OpenLocal("test", &gateway.Client{BaseURL: modelServer.URL, APIKey: "key", Model: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go service.Run(ctx)
	w := request(t, service, "POST", "/v1/jobs", `{"request_id":"file-test","text":"write"}`, 202)
	var queued Job
	if err := json.Unmarshal(w.Body.Bytes(), &queued); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		w = request(t, service, "GET", "/v1/jobs/"+queued.JobID, "", 200)
		var job Job
		_ = json.Unmarshal(w.Body.Bytes(), &job)
		if job.Status == "succeeded" {
			break
		}
		if job.Status == "failed" || time.Now().After(deadline) {
			t.Fatalf("job: %s", w.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(base, "otsoos", "task-service", "workspaces", queued.TaskID, "hello.txt"))
	if err != nil || string(data) != "ok" {
		t.Fatalf("file=%q err=%v", data, err)
	}
}

func TestImportConversation(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "state.json"), "test", func(context.Context, []agent.Message) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.ImportConversation([]agent.Message{{Role: "system", Content: "rules"}, {Role: "user", Content: "Question"}, {Role: "assistant", Content: "Answer"}})
	if err != nil {
		t.Fatal(err)
	}
	w := request(t, s, "GET", "/v1/tasks/"+id, "", 200)
	if !strings.Contains(w.Body.String(), "Question") || !strings.Contains(w.Body.String(), "Answer") {
		t.Fatal(w.Body.String())
	}
}

func TestMultiOwnerIsolation(t *testing.T) {
	master := "test-master"
	tokenA := serviceauth.UserToken(master, 42)
	tokenB := serviceauth.UserToken(master, 99)
	dir := t.TempDir()
	a, err := New(filepath.Join(dir, "a.json"), tokenA, func(context.Context, []agent.Message) (string, error) { return "A", nil })
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(filepath.Join(dir, "b.json"), tokenB, func(context.Context, []agent.Message) (string, error) { return "B", nil })
	if err != nil {
		t.Fatal(err)
	}
	multi := NewMulti()
	multi.Add(tokenA, a)
	multi.Add(tokenB, b)
	server := httptest.NewServer(multi)
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	multi.Run(ctx)
	clientA, err := cli.NewPollingService(server.URL, tokenA)
	if err != nil {
		t.Fatal(err)
	}
	clientB, err := cli.NewPollingService(server.URL, tokenB)
	if err != nil {
		t.Fatal(err)
	}
	idA, err := clientA.SendTurn(ctx, "", "from A", cli.ReplyOutput{Text: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	idB, err := clientB.SendTurn(ctx, "", "from B", cli.ReplyOutput{Text: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	listA, err := clientA.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	listB, err := clientB.ListTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 1 || len(listB) != 1 || listA[0].TaskID != idA || listB[0].TaskID != idB {
		t.Fatalf("crossed histories: A=%v B=%v", listA, listB)
	}
	if _, err := clientA.OpenTask(ctx, idB); err == nil {
		t.Fatal("A read B's task")
	}
	if _, err := clientB.OpenTask(ctx, idA); err == nil {
		t.Fatal("B read A's task")
	}
}

func TestTelegramCLIContinuationBothDirections(t *testing.T) {
	dir := t.TempDir()
	master := "test"
	token42 := serviceauth.UserToken(master, 42)
	token99 := serviceauth.UserToken(master, 99)
	a, err := New(filepath.Join(dir, "a.json"), token42, func(_ context.Context, m []agent.Message) (string, error) { return "A: " + m[len(m)-1].Content, nil })
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(filepath.Join(dir, "b.json"), token99, func(_ context.Context, m []agent.Message) (string, error) { return "B: " + m[len(m)-1].Content, nil })
	if err != nil {
		t.Fatal(err)
	}
	multi := NewMulti()
	multi.Add(token42, a)
	multi.Add(token99, b)
	server := httptest.NewServer(multi)
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	multi.Run(ctx)
	cli42, _ := cli.NewPollingService(server.URL, token42)
	cli99, _ := cli.NewPollingService(server.URL, token99)
	tgAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true,"result":{}}`)) }))
	defer tgAPI.Close()
	bot := telegram.Bot{Token: "fake", APIURL: tgAPI.URL, HTTP: tgAPI.Client(), TaskIDs: map[int64]string{}}
	bot.BackendFor = func(id int64) cli.TaskBackend {
		if id == 42 {
			return cli42
		}
		return cli99
	}
	// Start in Telegram, continue in CLI.
	if err := bot.Handle(ctx, 42, "from Telegram"); err != nil {
		t.Fatal(err)
	}
	tasks42, err := cli42.ListTasks(ctx)
	if err != nil || len(tasks42) != 1 {
		t.Fatalf("tasks=%v err=%v", tasks42, err)
	}
	_, err = cli42.SendTurn(ctx, tasks42[0].TaskID, "from CLI", cli.ReplyOutput{Text: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	// Start in CLI, select the latest task in Telegram and continue there.
	id99, err := cli99.SendTurn(ctx, "", "from CLI", cli.ReplyOutput{Text: func(string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if err := bot.Handle(ctx, 99, "/resume"); err != nil {
		t.Fatal(err)
	}
	if bot.TaskIDs[99] != id99 {
		t.Fatalf("resumed %q, want %q", bot.TaskIDs[99], id99)
	}
	if err := bot.Handle(ctx, 99, "from Telegram"); err != nil {
		t.Fatal(err)
	}
	history99, err := cli99.OpenTask(ctx, id99)
	if err != nil || len(history99.Turns) != 2 || history99.Turns[1].UserText != "from Telegram" {
		t.Fatalf("history=%v err=%v", history99, err)
	}
	if _, err := cli99.OpenTask(ctx, tasks42[0].TaskID); err == nil {
		t.Fatal("cross-user history was visible")
	}
}
