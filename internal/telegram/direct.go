package telegram

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"otsoos/internal/agent"
	"otsoos/internal/cli"
	"otsoos/internal/gateway"
)

// DirectBackend provides a local conversation until the shared task service exists.
type DirectBackend struct {
	Dir   string
	Model *gateway.Client
}

func (d *DirectBackend) SendTurn(ctx context.Context, taskID, text string, output cli.ReplyOutput) (string, error) {
	if taskID == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return "", err
		}
		taskID = hex.EncodeToString(id[:])
	}
	if len(taskID) != 32 {
		return "", fmt.Errorf("invalid local task ID")
	}
	for _, r := range taskID {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return "", fmt.Errorf("invalid local task ID")
		}
	}
	path := filepath.Join(d.Dir, taskID+".json")
	history := []agent.Message{{Role: "system", Content: "Ты персональный ассистент. Отвечай на языке пользователя. Если инструментов нет, не утверждай, что выполнил действия с файлами или внешними сервисами."}}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &history); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	history = append(history, agent.Message{Role: "user", Content: text})
	reply, err := d.Model.Complete(ctx, history, nil)
	if err != nil {
		return "", err
	}
	if reply.Content == "" || len(reply.ToolCalls) != 0 {
		return "", fmt.Errorf("model did not return a text answer")
	}
	history = append(history, reply)
	data, err := json.Marshal(history)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(d.Dir, 0700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(d.Dir, "dialog-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return taskID, output.Text(reply.Content)
}

func (d *DirectBackend) ListTasks(context.Context) ([]cli.TaskSummary, error) { return nil, nil }
func (d *DirectBackend) OpenTask(context.Context, string) (cli.TaskHistory, error) {
	return cli.TaskHistory{}, fmt.Errorf("not supported in direct mode")
}
func (d *DirectBackend) WatchJob(context.Context, string, cli.ReplyOutput) error {
	return fmt.Errorf("not supported in direct mode")
}
