package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otsoos/internal/cli"
	"otsoos/internal/reminder"
)

type fakeTasks struct {
	calls        int
	taskID, text string
}

func TestPollingConflictIsRecognizable(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"description":"another getUpdates"}`))
	}))
	defer api.Close()
	bot := Bot{Token: "test", APIURL: api.URL, HTTP: api.Client()}
	if err := bot.Poll(context.Background()); !errors.Is(err, ErrPollingConflict) {
		t.Fatalf("got %v", err)
	}
}

func TestReminderDeliveryThroughTelegramAfterRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "reminders.db")
	store, err := reminder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(time.Hour)
	if _, err = store.Create(ctx, 42, "проверить отчёт", due, "Europe/Moscow", "once"); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = reminder.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ChatID int64  `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.ChatID != 42 || !strings.Contains(body.Text, "проверить отчёт") {
			t.Errorf("unexpected delivery: %+v", body)
		}
		calls++
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":123}}`))
	}))
	defer api.Close()
	bot := Bot{Token: "test", AllowedUsers: map[int64]bool{42: true}, APIURL: api.URL, HTTP: api.Client()}
	for range 2 {
		if err := store.Tick(ctx, due, bot.SendReminder); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("deliveries: %d", calls)
	}
	if _, err := bot.SendReminder(ctx, 99, "not allowed"); err == nil {
		t.Fatal("sent to unauthorized user")
	}
}

type failedThenWorking struct{ fakeTasks }

func (f *failedThenWorking) SendTurn(ctx context.Context, id, text string, out cli.ReplyOutput) (string, error) {
	if f.calls == 0 {
		f.calls++
		return "task_1", &cli.JobFailedError{Cause: errors.New("model_unavailable")}
	}
	return f.fakeTasks.SendTurn(ctx, id, text, out)
}

func TestFailedJobDoesNotBlockNextUpdate(t *testing.T) {
	sent := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getUpdates") {
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":1,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"old"}},{"update_id":2,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"new"}}]}`))
		} else {
			sent++
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
		}
	}))
	defer api.Close()
	backend := &failedThenWorking{}
	bot := Bot{Token: "test", AllowedUsers: map[int64]bool{42: true}, APIURL: api.URL, HTTP: api.Client(), Tasks: backend}
	if err := bot.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if bot.Offset != 3 || backend.calls != 2 || backend.text != "new" || sent != 2 {
		t.Fatalf("offset=%d calls=%d text=%s sent=%d", bot.Offset, backend.calls, backend.text, sent)
	}
}

func (f *fakeTasks) SendTurn(_ context.Context, id, text string, out cli.ReplyOutput) (string, error) {
	f.calls++
	f.taskID = id
	f.text = text
	_ = out.Text("Ответ")
	return "task_1", nil
}
func (f *fakeTasks) ListTasks(context.Context) ([]cli.TaskSummary, error) { return nil, nil }
func (f *fakeTasks) OpenTask(context.Context, string) (cli.TaskHistory, error) {
	return cli.TaskHistory{}, nil
}
func (f *fakeTasks) WatchJob(context.Context, string, cli.ReplyOutput) error { return nil }

func TestPrivateMessageToService(t *testing.T) {
	var sent []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":1,"message":{"chat":{"id":42,"type":"private"},"from":{"id":42},"text":"Привет"}},{"update_id":2,"message":{"chat":{"id":99,"type":"private"},"from":{"id":99},"text":"Не мой запрос"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			sent = append(sent, body.Text)
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer api.Close()
	backend := &fakeTasks{}
	bot := Bot{Token: "test", AllowedUsers: map[int64]bool{42: true}, APIURL: api.URL, HTTP: api.Client(), Tasks: backend}
	if err := bot.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if backend.calls != 1 || backend.text != "Привет" || bot.Offset != 3 || bot.TaskIDs[42] != "task_1" || len(sent) != 1 || !strings.Contains(sent[0], "Ответ") {
		t.Fatalf("calls=%d offset=%d task=%s sent=%v", backend.calls, bot.Offset, bot.TaskIDs[42], sent)
	}
}

func TestMultipleAllowedUsers(t *testing.T) {
	users, err := ParseUserIDs("42, 99")
	if err != nil || !users[42] || !users[99] || len(users) != 2 {
		t.Fatalf("users=%v err=%v", users, err)
	}
}
