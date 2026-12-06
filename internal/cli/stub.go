package cli

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"time"
)

type stubTask struct {
	summary TaskSummary
	turns   []TaskTurn
}

type stubBackend struct {
	tasks map[string]*stubTask
}

func NewStub() *stubBackend {
	return &stubBackend{tasks: make(map[string]*stubTask)}
}

func (s *stubBackend) ListTasks(context.Context) ([]TaskSummary, error) {
	tasks := make([]TaskSummary, 0, len(s.tasks))
	for _, task := range s.tasks {
		tasks = append(tasks, task.summary)
	}
	return tasks, nil
}

func (s *stubBackend) OpenTask(_ context.Context, taskID string) (TaskHistory, error) {
	task, ok := s.tasks[taskID]
	if !ok {
		return TaskHistory{}, fmt.Errorf("диалог %q не найден", taskID)
	}
	return TaskHistory{Turns: slices.Clone(task.turns)}, nil
}

func (s *stubBackend) SendTurn(_ context.Context, taskID, text string, output ReplyOutput) (string, error) {
	task := s.tasks[taskID]
	if taskID == "" {
		taskID = rand.Text()
		task = &stubTask{summary: TaskSummary{TaskID: taskID, Title: text}}
		s.tasks[taskID] = task
	}
	if task == nil {
		return "", fmt.Errorf("диалог %q не найден", taskID)
	}

	answer := fmt.Sprintf("Ты написал «%s».", text)
	if text == "Что я написал сначала?" && len(task.turns) != 0 {
		answer = fmt.Sprintf("В начале ты написал «%s».", task.turns[0].UserText)
	}
	task.turns = append(task.turns, TaskTurn{UserText: text, Answer: answer})
	task.summary.UpdatedAt = time.Now()
	return taskID, output.Text(answer)
}

func (*stubBackend) WatchJob(_ context.Context, jobID string, _ ReplyOutput) error {
	return fmt.Errorf("активный ход %q не найден", jobID)
}
