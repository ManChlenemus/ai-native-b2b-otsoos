package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/cli"
)

func TestCalendarPromptUsesLocalDate(t *testing.T) {
	location := time.FixedZone("Europe/Moscow", 3*60*60)
	now := time.Date(2026, 12, 6, 22, 0, 0, 0, time.UTC)
	message := calendarTimePrompt(now, location)
	if message.Role != "system" || !strings.Contains(message.Content, "2026-12-07") ||
		!strings.Contains(message.Content, "Europe/Moscow") {
		t.Fatalf("unexpected calendar context: %+v", message)
	}
}

func TestCalendarRunnerSuppliesOneSystemMessagePerTurn(t *testing.T) {
	location := time.FixedZone("Europe/Moscow", 3*60*60)
	runner := &calendarTestRunner{t: t}
	send := cli.NewLocal(calendarRunner{Runner: runner, location: location})
	for _, question := range []string{"Что завтра?", "А послезавтра?"} {
		if err := send(t.Context(), question, func(string) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if runner.turns != 2 {
		t.Fatalf("got %d turns, want 2", runner.turns)
	}
}

type calendarTestRunner struct {
	t     *testing.T
	turns int
}

func (r *calendarTestRunner) Run(_ context.Context, messages []agent.Message) ([]agent.Message, error) {
	r.t.Helper()
	r.turns++
	if len(messages) != 2*r.turns || messages[0].Role != "system" ||
		messages[len(messages)-1].Role != "user" {
		r.t.Fatalf("unexpected messages on turn %d: %+v", r.turns, messages)
	}
	for _, message := range messages[1:] {
		if message.Role == "system" {
			r.t.Fatalf("old calendar context persisted: %+v", messages)
		}
	}
	return append(messages, agent.Message{Role: "assistant", Content: "Ответ"}), nil
}
