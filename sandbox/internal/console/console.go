package console

import (
	"ai-native-b2b/sandbox"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

type line struct {
	text string
	err  error
}
type Console struct {
	lines       <-chan line
	out, diag   io.Writer
	interactive bool
	agent       bool
}

func New(ctx context.Context, in io.Reader, out, diag io.Writer, interactive bool) *Console {
	lines := make(chan line)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 4096), 1024*1024)
		for scanner.Scan() {
			select {
			case lines <- line{text: scanner.Text()}:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case lines <- line{err: err}:
			case <-ctx.Done():
			}
		}
	}()
	return &Console{lines, out, diag, interactive, false}
}
func NewAgent(ctx context.Context, in io.Reader, out, diag io.Writer, interactive bool) *Console {
	c := New(ctx, in, out, diag, interactive)
	c.agent = true
	return c
}

func parseCall(line string) (string, error) {
	var call struct {
		Tool      string `json:"tool"`
		Arguments struct {
			Command string `json:"command"`
		} `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(line), &call); err != nil {
		return "", err
	}
	if call.Tool != "shell" || strings.TrimSpace(call.Arguments.Command) == "" {
		return "", fmt.Errorf("expected shell with a non-empty arguments.command")
	}
	return call.Arguments.Command, nil
}
func (c *Console) Receive(ctx context.Context) (string, error) {
	for {
		if c.interactive {
			prompt := "sandbox> "
			if c.agent {
				prompt = "agent> "
			}
			if _, err := fmt.Fprint(c.diag, prompt); err != nil {
				return "", err
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case item, ok := <-c.lines:
			if !ok {
				return "", io.EOF
			}
			if item.err != nil {
				return "", item.err
			}
			switch strings.TrimSpace(item.text) {
			case ":quit":
				return "", io.EOF
			case "":
				continue
			}
			if c.agent {
				command, err := parseCall(item.text)
				if err != nil {
					if err := json.NewEncoder(c.out).Encode(map[string]string{"error": err.Error()}); err != nil {
						return "", err
					}
					continue
				}
				return command, nil
			}
			return item.text, nil
		}
	}
}
func (c *Console) Send(_ context.Context, r sandbox.Result) error {
	if c.agent {
		return json.NewEncoder(c.out).Encode(r)
	}
	if _, err := io.WriteString(c.out, r.Stdout); err != nil {
		return err
	}
	if _, err := io.WriteString(c.diag, r.Stderr); err != nil {
		return err
	}
	if r.Truncated {
		if _, err := fmt.Fprintln(c.diag, "[output truncated]"); err != nil {
			return err
		}
	}
	if r.ExitCode != 0 {
		_, err := fmt.Fprintf(c.diag, "[exit %d]\n", r.ExitCode)
		return err
	}
	return nil
}
