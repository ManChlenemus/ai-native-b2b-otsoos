package taskservice_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/cli"
	"otsoos/internal/gateway"
	"otsoos/internal/observability"
	"otsoos/internal/taskservice"
	"otsoos/internal/telegram"
)

func TestTelegramRestartCLI(t *testing.T) {
	base := os.Getenv("OTSOOS_SMOKE_GATEWAY")
	if base == "" {
		t.Skip("requires the synthetic LiteLLM observability stack")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	recorder, flush := observability.NewRuntime(ctx, "otsoos-service", io.Discard)
	defer flush()
	client := &gateway.Client{BaseURL: base, APIKey: os.Getenv("OTSOOS_SMOKE_KEY"), Model: "assistant", Recorder: recorder}
	path := filepath.Join(t.TempDir(), "state.json")
	engine := func(ctx context.Context, messages []agent.Message) (string, error) {
		runner := agent.Agent{Model: client, Recorder: recorder}
		reply, err := runner.Run(ctx, messages)
		if err != nil {
			return "", err
		}
		return reply[len(reply)-1].Content, nil
	}
	open := func() (*httptest.Server, func()) {
		s, err := taskservice.NewWithRecorder(path, "fixture", engine, recorder)
		if err != nil {
			t.Fatal(err)
		}
		worker, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); s.Run(worker) }()
		httpServer := httptest.NewServer(s)
		return httpServer, func() { httpServer.Close(); stop(); <-done }
	}
	first, stop := open()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	telegramBackend, err := cli.NewPollingService(first.URL, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	botAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/botfixture/getUpdates" {
			fmt.Fprint(w, `{"ok":true,"result":[{"update_id":1,"message":{"chat":{"id":1,"type":"private"},"from":{"id":1},"text":"First turn from Telegram"}}]}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	}))
	defer botAPI.Close()
	bot := telegram.Bot{Token: "fixture", APIURL: botAPI.URL, AllowedUsers: map[int64]bool{1: true}, Tasks: telegramBackend}
	if err := bot.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	stop()
	stop = nil
	second, stopSecond := open()
	defer stopSecond()
	cliBackend, err := cli.NewService(second.URL, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := cliBackend.ListTasks(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].TaskID != bot.TaskIDs[1] {
		t.Fatalf("resume: %v, %d tasks", err, len(tasks))
	}
	task := tasks[0].TaskID
	history, err := cliBackend.OpenTask(ctx, task)
	if err != nil || len(history.Turns) != 1 || history.Turns[0].Answer != "ok" {
		t.Fatalf("first turn missing after restart: %v", err)
	}
	if _, err := cliBackend.SendTurn(ctx, task, "Second turn from CLI", cli.ReplyOutput{Text: func(string) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		TraceParents map[string]string `json:"trace_parents"`
		Tasks        map[string]struct {
			Jobs []string `json:"jobs"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	jobs := saved.Tasks[task].Jobs
	if len(jobs) != 2 || len(saved.TraceParents[jobs[0]]) != 55 || len(saved.TraceParents[jobs[1]]) != 55 || saved.TraceParents[jobs[0]][3:35] == saved.TraceParents[jobs[1]][3:35] {
		t.Fatal("expected two durable, distinct trace contexts in one task")
	}
	for _, job := range jobs {
		t.Logf("job=%s trace=%s", job, saved.TraceParents[job][3:35])
	}
}
