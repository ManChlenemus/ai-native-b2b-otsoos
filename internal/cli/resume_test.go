package cli

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type submission struct {
	taskID string
	text   string
}

type taskBackendFake struct {
	tasks     []TaskSummary
	histories map[string]TaskHistory
	opened    []string
	sent      []submission
	watched   []string
}

func (f *taskBackendFake) ListTasks(context.Context) ([]TaskSummary, error) {
	return f.tasks, nil
}

func (f *taskBackendFake) OpenTask(_ context.Context, taskID string) (TaskHistory, error) {
	f.opened = append(f.opened, taskID)
	history, ok := f.histories[taskID]
	if !ok {
		return TaskHistory{}, fmt.Errorf("unknown test task %q", taskID)
	}
	return history, nil
}

func (f *taskBackendFake) SendTurn(_ context.Context, taskID, text string, output ReplyOutput) (string, error) {
	f.sent = append(f.sent, submission{taskID: taskID, text: text})
	if taskID == "" {
		taskID = "local-task"
	}
	return taskID, output.Text("Следующий ответ")
}

func (f *taskBackendFake) WatchJob(_ context.Context, jobID string, output ReplyOutput) error {
	f.watched = append(f.watched, jobID)
	return output.Text("Готовый ответ хода")
}

func TestResumeSelectsTelegramHistory(t *testing.T) {
	old := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	recent := old.Add(time.Hour)
	fake := &taskBackendFake{
		tasks: []TaskSummary{
			{TaskID: "task_cli", Title: "Локальный диалог", UpdatedAt: old},
			{TaskID: "task_telegram", Title: "Диалог из Telegram", UpdatedAt: recent},
		},
		histories: map[string]TaskHistory{
			"task_telegram": {Turns: []TaskTurn{{UserText: "Запомни встречу", Answer: "Встреча в 15:00"}}},
		},
	}
	var out, diagnostics bytes.Buffer
	input := strings.NewReader("/resume\n9\n1\nВо сколько?\n/exit\n")
	if err := RunWithResume(t.Context(), input, &out, &diagnostics, fake); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"1. Диалог из Telegram (2026-12-06 13:00:00 UTC)",
		"2. Локальный диалог (2026-12-06 12:00:00 UTC)",
		"Неверный номер",
	} {
		if !strings.Contains(diagnostics.String(), want) {
			t.Errorf("missing %q in %q", want, diagnostics.String())
		}
	}
	if want := "Вы > Запомни встречу\nАгент > Встреча в 15:00\nСледующий ответ\n"; out.String() != want {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
	if !slices.Equal(fake.opened, []string{"task_telegram"}) ||
		!slices.Equal(fake.sent, []submission{{taskID: "task_telegram", text: "Во сколько?"}}) {
		t.Fatalf("opened %v, sent %v", fake.opened, fake.sent)
	}
}

func TestResumeCancelKeepsCurrentTask(t *testing.T) {
	fake := &taskBackendFake{tasks: []TaskSummary{{TaskID: "other", Title: "Другой диалог"}}}
	var out, diagnostics bytes.Buffer
	input := strings.NewReader("Первый вопрос\n/resume\n\nУточнение\n/exit\n")
	if err := RunWithResume(t.Context(), input, &out, &diagnostics, fake); err != nil {
		t.Fatal(err)
	}
	want := []submission{{text: "Первый вопрос"}, {taskID: "local-task", text: "Уточнение"}}
	if len(fake.opened) != 0 || !slices.Equal(fake.sent, want) {
		t.Fatalf("opened %v, sent %v, want %v", fake.opened, fake.sent, want)
	}
}

func TestResumeEmptyListKeepsReadingInput(t *testing.T) {
	fake := &taskBackendFake{}
	var out, diagnostics bytes.Buffer
	input := strings.NewReader("/resume\nПервый вопрос\n/exit\n")
	if err := RunWithResume(t.Context(), input, &out, &diagnostics, fake); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diagnostics.String(), "Пока нет диалогов") ||
		!slices.Equal(fake.sent, []submission{{text: "Первый вопрос"}}) {
		t.Fatalf("diagnostics = %q, sent = %v", diagnostics.String(), fake.sent)
	}
}

func TestResumeOpensActiveJobOnce(t *testing.T) {
	fake := &taskBackendFake{
		tasks: []TaskSummary{{TaskID: "task_telegram", Title: "Открытая задача"}},
		histories: map[string]TaskHistory{
			"task_telegram": {
				Turns:       []TaskTurn{{UserText: "Подготовь ответ"}},
				ActiveJobID: "job_1",
			},
		},
	}
	var out, diagnostics bytes.Buffer
	input := strings.NewReader("/resume\n1\nУточнение\n/exit\n")
	if err := RunWithResume(t.Context(), input, &out, &diagnostics, fake); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.watched, []string{"job_1"}) ||
		!slices.Equal(fake.sent, []submission{{taskID: "task_telegram", text: "Уточнение"}}) {
		t.Fatalf("watched %v, sent %v", fake.watched, fake.sent)
	}
	if want := "Вы > Подготовь ответ\nГотовый ответ хода\nСледующий ответ\n"; out.String() != want {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
}

func TestResumeOnStubRestoresHistory(t *testing.T) {
	var out, diagnostics bytes.Buffer
	input := strings.NewReader("Привет\n/resume\n1\nЧто я написал сначала?\n/exit\n")
	if err := RunWithResume(t.Context(), input, &out, &diagnostics, NewStub()); err != nil {
		t.Fatal(err)
	}
	const want = "Ты написал «Привет».\nВы > Привет\nАгент > Ты написал «Привет».\nВ начале ты написал «Привет».\n"
	if out.String() != want {
		t.Errorf("stdout = %q, want %q", out.String(), want)
	}
}
