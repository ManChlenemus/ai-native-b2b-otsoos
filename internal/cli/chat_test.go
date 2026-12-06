package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestRunWithStub(t *testing.T) {
	input := strings.NewReader("Привет\nЧто я написал сначала?\n/exit\nлишняя реплика\n")
	var out, diagnostics bytes.Buffer
	if err := RunWithResume(context.Background(), input, &out, &diagnostics, NewStub()); err != nil {
		t.Fatal(err)
	}
	const want = "Ты написал «Привет».\nВ начале ты написал «Привет».\n"
	if out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}

	var requests []string
	for _, line := range strings.Split(diagnostics.String(), "\n") {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var entry struct {
			RequestID  string `json:"request_id"`
			DurationMS *int64 `json:"duration_ms"`
			Outcome    string `json:"outcome"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid log entry %q: %v", line, err)
		}
		if entry.RequestID == "" || entry.DurationMS == nil || *entry.DurationMS < 0 || entry.Outcome != "ok" {
			t.Fatalf("incomplete request log: %s", line)
		}
		requests = append(requests, entry.RequestID)
	}
	if len(requests) != 2 || requests[0] == requests[1] {
		t.Fatalf("expected two distinct request IDs, got %q", requests)
	}
}

func TestRunInputAndRecovery(t *testing.T) {
	input := strings.NewReader("\r\n  \r\nошибка\r\nследующая реплика")
	var out, diagnostics bytes.Buffer
	var messages []string
	send := func(_ context.Context, text string, emit Emit) error {
		messages = append(messages, text)
		if text == "ошибка" {
			return errors.New("исполнитель не ответил")
		}
		return emit("готово")
	}
	if err := Run(context.Background(), input, &out, &diagnostics, send); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ошибка", "следующая реплика"}; !slices.Equal(messages, want) {
		t.Fatalf("sent %q, want %q", messages, want)
	}
	if out.String() != "готово\n" {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
	if log := diagnostics.String(); !strings.Contains(log, "исполнитель не ответил") ||
		!strings.Contains(log, `"outcome":"error"`) {
		t.Fatalf("request failure missing from diagnostics: %q", log)
	}
}

func TestRunKeepsTerminalOutputPlain(t *testing.T) {
	var out, diagnostics bytes.Buffer
	send := func(_ context.Context, _ string, emit Emit) error {
		if err := emit("Привет\x1b\tмир\r\nстрока\u009b!"); err != nil {
			return err
		}
		return errors.New("ошибка\a")
	}
	input := strings.NewReader("запрос\n/exit\n")
	if err := Run(context.Background(), input, &out, &diagnostics, send); err != nil {
		t.Fatal(err)
	}
	if want := "Привет\tмир\nстрока!\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
	if log := diagnostics.String(); !strings.Contains(log, "Ошибка запроса: ошибка\n") {
		t.Fatalf("expected plain diagnostic, got %q", log)
	}
}
