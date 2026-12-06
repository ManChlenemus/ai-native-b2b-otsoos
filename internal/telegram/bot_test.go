package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otsoos/internal/cli"
)

type fakeTasks struct {
	calls        int
	taskID, text string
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
