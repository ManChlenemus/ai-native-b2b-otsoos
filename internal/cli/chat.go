package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode"
)

type Emit func(string) error

type SendFunc func(context.Context, string, Emit) error

func Run(ctx context.Context, in io.Reader, out, diagnostics io.Writer, send SendFunc) error {
	return run(ctx, in, out, diagnostics, send, nil)
}

func run(ctx context.Context, in io.Reader, out, diagnostics io.Writer, send SendFunc, session *resumeSession) error {
	reader := bufio.NewReader(in)
	logger := slog.New(slog.NewJSONHandler(diagnostics, nil))
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(diagnostics, "Вы >"); err != nil {
			return err
		}
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("чтение ввода: %w", readErr)
		}

		text := strings.TrimSpace(line)
		switch text {
		case "/exit":
			return nil
		case "/resume":
			err := session.resume(ctx, reader, out, diagnostics)
			if errors.Is(err, errExit) {
				return nil
			}
			if err != nil {
				return err
			}
		case "":
		default:
			if err := sendTurn(ctx, text, out, diagnostics, logger, send); err != nil {
				return err
			}
		}
		if readErr != nil {
			return nil
		}
	}
}

func sendTurn(ctx context.Context, text string, out, diagnostics io.Writer, logger *slog.Logger, send SendFunc) error {
	requestID := rand.Text()
	start := time.Now()
	requestErr, writeErr := writeReply(out, func(emit Emit) error {
		return send(ctx, text, emit)
	})
	duration := time.Since(start).Milliseconds()
	if writeErr != nil {
		return writeErr
	}
	if requestErr != nil {
		logger.Error("Запрос агента", "request_id", requestID, "duration_ms", duration, "outcome", "error")
		_, err := fmt.Fprintf(diagnostics, "Ошибка запроса: %s\n", terminalText(requestErr.Error()))
		return err
	}
	logger.Info("Запрос агента", "request_id", requestID, "duration_ms", duration, "outcome", "ok")
	return nil
}

func writeReply(out io.Writer, reply func(Emit) error) (replyErr, writeErr error) {
	var wrote bool
	replyErr = reply(func(fragment string) error {
		fragment = terminalText(fragment)
		if fragment != "" && writeErr == nil {
			wrote = true
			_, writeErr = io.WriteString(out, fragment)
		}
		return writeErr
	})
	if wrote && writeErr == nil {
		_, writeErr = fmt.Fprintln(out)
	}
	return replyErr, writeErr
}

func terminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}
