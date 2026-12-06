package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"otsoos/internal/agent"
	"otsoos/internal/googlecalendar"
)

func configureGoogleCalendar(ctx context.Context, diagnostics io.Writer, dir string) (agent.Tool, *time.Location, error) {
	credentials := filepath.Join(dir, "credentials.json")
	if _, err := os.Stat(credentials); errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}

	location, err := calendarLocation()
	if err != nil {
		return nil, nil, err
	}

	loginCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	loginCtx, cancel := context.WithTimeout(loginCtx, 3*time.Minute)
	defer cancel()
	client, err := googlecalendar.Connect(loginCtx, credentials, filepath.Join(dir, "token.json"), func(authURL string) error {
		return openCalendarBrowser(loginCtx, diagnostics, authURL)
	})
	if err != nil {
		return nil, nil, err
	}
	return googlecalendar.NewTool(client, location), location, nil
}

func openCalendarBrowser(ctx context.Context, diagnostics io.Writer, authURL string) error {
	if _, err := fmt.Fprintln(diagnostics, "Подтверди доступ на чтение Google Календаря в браузере."); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", authURL)
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", authURL)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", authURL)
	}
	if err := cmd.Run(); err != nil {
		_, err = fmt.Fprintf(diagnostics, "Открой ссылку в браузере на этом компьютере.\n%s\n", authURL)
		return err
	}
	return nil
}
