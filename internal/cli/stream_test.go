package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunStreamsReplyFragments(t *testing.T) {
	input := strings.NewReader("запрос\n/exit\n")
	var out, diagnostics bytes.Buffer
	send := func(_ context.Context, _ string, emit Emit) error {
		if err := emit("Первая часть"); err != nil {
			return err
		}
		if want := "Первая часть"; out.String() != want {
			t.Errorf("stdout after first fragment = %q, want %q", out.String(), want)
		}
		return emit(", вторая часть.")
	}
	if err := Run(context.Background(), input, &out, &diagnostics, send); err != nil {
		t.Fatal(err)
	}
	if want := "Первая часть, вторая часть.\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
}

func TestRunRecoversAfterPartialReply(t *testing.T) {
	input := strings.NewReader("первый запрос\nследующий запрос\n/exit\n")
	var out, diagnostics bytes.Buffer
	streamErr := errors.New("поток прерван")
	send := func(_ context.Context, text string, emit Emit) error {
		switch text {
		case "первый запрос":
			if err := emit("Начало ответа"); err != nil {
				return err
			}
			return streamErr
		case "следующий запрос":
			return emit("Следующий ответ.")
		default:
			t.Errorf("unexpected request: %q", text)
			return nil
		}
	}
	if err := Run(context.Background(), input, &out, &diagnostics, send); err != nil {
		t.Fatal(err)
	}
	if want := "Начало ответа\nСледующий ответ.\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
	if log := diagnostics.String(); !strings.Contains(log, streamErr.Error()) {
		t.Fatalf("stream error missing from diagnostics: %q", log)
	}
}
