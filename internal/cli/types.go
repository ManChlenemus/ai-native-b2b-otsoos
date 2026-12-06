package cli

import (
	"context"
	"time"
)

type Emit func(string) error
type ReplyOutput struct {
	Text    Emit
	Waiting func() error
}
type TaskSummary struct {
	TaskID    string    `json:"task_id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
}
type TaskTurn struct{ UserText, Answer, Error string }
type TaskHistory struct {
	Turns                        []TaskTurn
	ActiveJobID, ActiveJobStatus string
}
type TaskBackend interface {
	ListTasks(context.Context) ([]TaskSummary, error)
	OpenTask(context.Context, string) (TaskHistory, error)
	SendTurn(context.Context, string, string, ReplyOutput) (string, error)
	WatchJob(context.Context, string, ReplyOutput) error
}
