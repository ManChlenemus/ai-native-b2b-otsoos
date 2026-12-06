package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"time"

	"otsoos/internal/gateway"
	"otsoos/internal/observability"
	"otsoos/internal/serviceauth"
	"otsoos/internal/taskservice"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	master, err := serviceauth.Token()
	if err != nil {
		return err
	}
	model, err := gateway.NewFromEnv()
	if err != nil {
		return err
	}
	recorder, closeTelemetry := observability.NewRuntime(context.Background(), "otsoos-service", os.Stderr)
	defer closeTelemetry()
	model.Recorder = recorder
	users, err := serviceauth.AllowedUsers()
	if err != nil {
		return err
	}
	multi := taskservice.NewMulti()
	for i, id := range users {
		userToken := serviceauth.UserToken(master, id)
		service, err := taskservice.OpenLocalFor(userToken, model, id, i == 0)
		if err != nil {
			return err
		}
		multi.Add(userToken, service)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	address := "http://" + listener.Addr().String()
	if err := serviceauth.SetLocalURL(address); err != nil {
		return err
	}
	multi.Run(ctx)
	server := &http.Server{Handler: multi, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	fmt.Fprintln(os.Stderr, "Task service listening on", address)
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
