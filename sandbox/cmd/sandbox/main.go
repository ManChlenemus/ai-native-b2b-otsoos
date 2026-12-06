package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"

	"ai-native-b2b/sandbox"
	"ai-native-b2b/sandbox/commandloop"
	"ai-native-b2b/sandbox/internal/console"
	"io"
	"log"
	"os"
	"os/signal"
)

func run(ctx context.Context, path string, agent bool) (err error) {
	cfg := sandbox.DefaultConfig()
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		decoder := json.NewDecoder(f)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&cfg); err != nil {
			return fmt.Errorf("config: %w", err)
		}
		if decoder.Decode(new(any)) != io.EOF {
			return fmt.Errorf("expected a single config object")
		}
	}
	session, err := sandbox.Create(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Close(context.Background())) }()
	stat, err := os.Stdin.Stat()
	if err != nil {
		return err
	}
	newConsole := console.New
	if agent {
		newConsole = console.NewAgent
		if stat.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprintln(os.Stderr, `{"tool":"shell","arguments":{"command":"echo hello"}}   (:quit to exit)`)
		}
	}
	return commandloop.Serve(ctx, session, newConsole(ctx, os.Stdin, os.Stdout, os.Stderr, stat.Mode()&os.ModeCharDevice != 0))
}

func main() {
	path := flag.String("config", "", "path to sandbox JSON configuration")
	agent := flag.Bool("agent", false, "read shell tool calls as JSON lines")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *path, *agent); err != nil {
		log.Fatal(err)
	}
}
