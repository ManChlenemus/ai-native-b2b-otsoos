package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/joho/godotenv"
	"otsoos/internal/agent"
	"otsoos/internal/cli"
	"otsoos/internal/gateway"
	"otsoos/internal/observability"
	"otsoos/internal/reminder"
	"otsoos/internal/serviceauth"
	"otsoos/internal/taskservice"
	"otsoos/internal/telegram"
)

type snapshot struct {
	Offset  int64            `json:"offset"`
	TaskIDs map[int64]string `json:"task_ids"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	values, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cannot read .env: %w", err)
	}
	get := func(key string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return values[key]
	}
	token := get("TELEGRAM_BOT_TOKEN")
	if token == "" {
		return fmt.Errorf("set TELEGRAM_BOT_TOKEN")
	}
	allowed, err := telegram.ParseUserIDs(get("TELEGRAM_ALLOWED_USER_IDS"))
	if err != nil {
		return err
	}
	users, err := serviceauth.AllowedUsers()
	if err != nil {
		return err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(base, "otsoos", "telegram")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	release, err := acquireBotLock(filepath.Join(dir, "bot-lock.db"))
	if err != nil {
		return err
	}
	defer release()
	statePath := filepath.Join(dir, "state.json")
	reminders, err := reminder.Open(filepath.Join(dir, "reminders.db"))
	if err != nil {
		return err
	}
	defer reminders.Close()
	var state snapshot
	if data, err := os.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	model, err := gateway.NewFromEnv()
	if err != nil {
		return err
	}
	recorder, closeTelemetry := observability.NewRuntime(context.Background(), "otsoos-service", os.Stderr)
	defer closeTelemetry()
	model.Recorder = recorder
	master, err := serviceauth.Token()
	if err != nil {
		return err
	}
	multi := taskservice.NewMulti()
	backends := make(map[int64]cli.TaskBackend)
	services := make(map[int64]*taskservice.Service)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	serviceURL := "http://" + listener.Addr().String()
	if err := serviceauth.SetLocalURL(serviceURL); err != nil {
		return err
	}
	for i, id := range users {
		userToken := serviceauth.UserToken(master, id)
		service, err := taskservice.OpenLocalFor(userToken, model, id, i == 0, reminder.Tools(reminders, id)...)
		if err != nil {
			return err
		}
		multi.Add(userToken, service)
		services[id] = service
		backend, err := cli.NewPollingService(serviceURL, userToken)
		if err != nil {
			return err
		}
		backends[id] = backend
	}
	httpServer := &http.Server{Handler: multi, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	multi.Run(ctx)
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
	}()
	go func() { _ = httpServer.Serve(listener) }()
	if state.TaskIDs == nil {
		state.TaskIDs = map[int64]string{}
	}
	for _, userID := range users {
		if oldID := state.TaskIDs[userID]; oldID != "" && len(oldID) == 32 {
			data, readErr := os.ReadFile(filepath.Join(dir, "dialogs", oldID+".json"))
			if readErr != nil {
				return fmt.Errorf("load previous Telegram conversation: %w", readErr)
			}
			var previous []agent.Message
			if err := json.Unmarshal(data, &previous); err != nil {
				return err
			}
			id, err := services[userID].ImportConversation(previous)
			if err != nil {
				return err
			}
			state.TaskIDs[userID] = id
			if err := saveState(statePath, state); err != nil {
				return err
			}
		}
	}
	bot := telegram.Bot{Token: token, AllowedUsers: allowed, TaskIDs: state.TaskIDs, Offset: state.Offset}
	bot.BackendFor = func(id int64) cli.TaskBackend { return backends[id] }
	bot.LocalFor = func(int64) bool { return false }
	bot.UnknownUser = func(id int64) {
		fmt.Fprintf(os.Stderr, "Telegram user ID %d is not in TELEGRAM_ALLOWED_USER_IDS\n", id)
	}
	deliveryCtx, stopDelivery := context.WithCancel(ctx)
	deliveryDone := make(chan struct{})
	go func() {
		defer close(deliveryDone)
		reminders.Run(deliveryCtx, bot.SendReminder, func(err error) { fmt.Fprintln(os.Stderr, "Reminder:", err) })
	}()
	defer func() { stopDelivery(); <-deliveryDone }()
	for ctx.Err() == nil {
		if err := bot.Poll(ctx); err != nil {
			if errors.Is(err, telegram.ErrPollingConflict) {
				return err
			}
			fmt.Fprintln(os.Stderr, "Telegram:", err)
			select {
			case <-ctx.Done():
				break
			case <-time.After(3 * time.Second):
			}
		}
		if err := saveState(statePath, snapshot{Offset: bot.Offset, TaskIDs: bot.TaskIDs}); err != nil {
			return err
		}
	}
	return nil
}

func saveState(statePath string, state snapshot) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(statePath), "state-*")
	if err != nil {
		return err
	}
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), statePath); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
