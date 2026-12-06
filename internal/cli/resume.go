package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

type TaskSummary struct {
	TaskID    string    `json:"task_id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
}

type TaskTurn struct {
	UserText string
	Answer   string
	Error    string
}

type TaskHistory struct {
	Turns           []TaskTurn
	ActiveJobID     string
	ActiveJobStatus string
}

type ReplyOutput struct {
	Text    Emit
	Waiting func() error
}

type TaskBackend interface {
	ListTasks(context.Context) ([]TaskSummary, error)
	OpenTask(ctx context.Context, taskID string) (TaskHistory, error)
	SendTurn(ctx context.Context, taskID, text string, output ReplyOutput) (string, error)
	WatchJob(ctx context.Context, jobID string, output ReplyOutput) error
}

var errExit = errors.New("exit requested")

type resumeSession struct {
	backend     TaskBackend
	diagnostics io.Writer
	taskID      string
}

func RunWithResume(ctx context.Context, in io.Reader, out, diagnostics io.Writer, backend TaskBackend) error {
	session := &resumeSession{backend: backend, diagnostics: diagnostics}
	return run(ctx, in, out, diagnostics, session.send, session)
}

func (s *resumeSession) send(ctx context.Context, text string, emit Emit) error {
	taskID, err := s.backend.SendTurn(ctx, s.taskID, text, ReplyOutput{
		Text: emit,
		Waiting: func() error {
			_, err := fmt.Fprintln(s.diagnostics, "Агент отвечает…")
			return err
		},
	})
	if taskID != "" {
		s.taskID = taskID
	}
	return err
}

func (s *resumeSession) resume(ctx context.Context, in *bufio.Reader, out, diagnostics io.Writer) error {
	if s == nil {
		_, err := fmt.Fprintln(diagnostics, "/resume недоступна в этом режиме.")
		return err
	}
	tasks, err := s.backend.ListTasks(ctx)
	if err != nil {
		return showResumeError(diagnostics, err)
	}
	if len(tasks) == 0 {
		_, err := fmt.Fprintln(diagnostics, "Пока нет диалогов.")
		return err
	}

	tasks = slices.Clone(tasks)
	slices.SortFunc(tasks, func(a, b TaskSummary) int {
		if byDate := b.UpdatedAt.Compare(a.UpdatedAt); byDate != 0 {
			return byDate
		}
		return cmp.Compare(a.TaskID, b.TaskID)
	})
	for i, task := range tasks {
		title := strings.Join(strings.Fields(terminalText(task.Title)), " ")
		updatedAt := task.UpdatedAt.Format("2006-01-02 15:04:05 MST")
		if _, err := fmt.Fprintf(diagnostics, "%d. %s (%s)\n", i+1, title, updatedAt); err != nil {
			return err
		}
	}
	for {
		if _, err := fmt.Fprintln(diagnostics, "Выбери номер диалога. Enter возвращает в чат."); err != nil {
			return err
		}
		line, readErr := in.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("чтение выбора диалога: %w", readErr)
		}
		choice := strings.TrimSpace(line)
		switch choice {
		case "":
			return nil
		case "/exit":
			return errExit
		}
		number, err := strconv.Atoi(choice)
		if err == nil && number >= 1 && number <= len(tasks) {
			return s.open(ctx, tasks[number-1].TaskID, out, diagnostics)
		}
		if _, err := fmt.Fprintln(diagnostics, "Неверный номер диалога."); err != nil {
			return err
		}
		if readErr != nil {
			return nil
		}
	}
}

func (s *resumeSession) open(ctx context.Context, taskID string, out, diagnostics io.Writer) error {
	history, err := s.backend.OpenTask(ctx, taskID)
	if err != nil {
		return showResumeError(diagnostics, err)
	}
	s.taskID = taskID
	for _, turn := range history.Turns {
		if _, err := fmt.Fprintf(out, "Вы > %s\n", terminalText(turn.UserText)); err != nil {
			return err
		}
		if turn.Answer != "" {
			if _, err := fmt.Fprintf(out, "Агент > %s\n", terminalText(turn.Answer)); err != nil {
				return err
			}
		}
		if turn.Error != "" {
			if _, err := fmt.Fprintf(out, "Ошибка хода — %s\n", terminalText(turn.Error)); err != nil {
				return err
			}
		}
	}
	if history.ActiveJobID == "" {
		return nil
	}
	status := "Подключаюсь к текущему ответу…"
	switch history.ActiveJobStatus {
	case jobQueued:
		status = "Ход в очереди…"
	case jobRunning:
		status = "Агент отвечает…"
	}
	if _, err := fmt.Fprintln(diagnostics, status); err != nil {
		return err
	}
	replyErr, writeErr := writeReply(out, func(emit Emit) error {
		return s.backend.WatchJob(ctx, history.ActiveJobID, ReplyOutput{Text: emit})
	})
	if writeErr != nil {
		return writeErr
	}
	if replyErr != nil {
		return showResumeError(diagnostics, replyErr)
	}
	return nil
}

func showResumeError(diagnostics io.Writer, err error) error {
	_, writeErr := fmt.Fprintf(diagnostics, "Ошибка /resume: %s\n", terminalText(err.Error()))
	return writeErr
}
