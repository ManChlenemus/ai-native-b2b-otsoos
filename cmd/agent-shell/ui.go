package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode"

	"otsoos/internal/agent"
)

type consoleUI struct {
	color, debug bool
	metadataOnly bool
	used, budget int
	facts        int
}

func newConsoleUI() *consoleUI {
	info, err := os.Stderr.Stat()
	return &consoleUI{color: err == nil && info.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"}
}

func terminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func (u *consoleUI) paint(code, text string) string {
	text = terminalText(text)
	if !u.color {
		return text
	}
	return "\x1b[" + code + "m" + text + "[0m"
}
func (u *consoleUI) status(text string) { fmt.Fprintln(os.Stderr, u.paint("90", "  "+text)) }
func (u *consoleUI) failure(err error) {
	if u.metadataOnly {
		fmt.Fprintln(os.Stderr, u.paint("31", "  ✗ Операция завершилась ошибкой."))
		return
	}
	fmt.Fprintln(os.Stderr, u.paint("31", "  ✗ "+err.Error()))
}
func (u *consoleUI) percent() string {
	if u.budget == 0 || u.used < 0 {
		return "—"
	}
	return fmt.Sprintf("~%d%%", 100*u.used/u.budget)
}
func (u *consoleUI) header(chat string, facts int) {
	u.facts = facts
	fmt.Fprintln(os.Stderr, u.paint("36", "\n╭─ OTSOOS ─────────────────────────────────────────────╮"))
	fmt.Fprintf(os.Stderr, "│ Чат: %s · Память: %d · Контекст: %s\n", u.paint("36", chat), facts, u.percent())
	fmt.Fprintln(os.Stderr, u.paint("36", "╰──────────────────────────────────────────────────────╯"))
	u.status("/help — команды · /exit — выход")
}
func (u *consoleUI) prompt(chat string) {
	fmt.Fprintln(os.Stderr, u.paint("90", "\n────────────────────────────────────────────────────────"))
	fmt.Fprintf(os.Stderr, "%s · память %d · контекст %s · /chat /new /facts /help\n", terminalText(chat), u.facts, u.percent())
	fmt.Fprint(os.Stderr, u.paint("36", "ты › "))
}
func (u *consoleUI) answer(text string) {
	fmt.Fprintln(os.Stdout, "\n"+u.paint("1", "агент ›")+" "+terminalText(text))
}

type visibleTool struct {
	agent.Tool
	ui *consoleUI
}

func (t visibleTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	name := t.Definition().Function.Name
	detail := name
	var request struct{ Command, Query, URL string }
	_ = json.Unmarshal(args, &request)
	if name == "shell" && !t.ui.metadataOnly {
		detail = "shell · " + request.Command
	}
	if name == "search_chat_history" && !t.ui.metadataOnly {
		detail = "Поиск по истории · " + request.Query
	}
	if name == "web_search" {
		detail = "Поиск в интернете · " + request.Query
	}
	if name == "read_web_page" {
		detail = "Читаю страницу · " + request.URL
	}
	t.ui.status("◌ " + detail)
	result, err := t.Tool.Execute(ctx, args)
	if err != nil {
		if t.ui.metadataOnly {
			t.ui.status("✗ " + name + " · ошибка")
		} else {
			t.ui.failure(err)
		}
	} else {
		status := "✓ " + name + " · выполнено"
		if name == "shell" {
			var output struct {
				ExitCode int `json:"exit_code"`
			}
			if json.Unmarshal([]byte(result), &output) == nil {
				status = fmt.Sprintf("✓ shell · код %d", output.ExitCode)
				if output.ExitCode != 0 {
					status = fmt.Sprintf("✗ shell · код %d", output.ExitCode)
				}
			}
		}
		if name == "search_chat_history" {
			var hits []historyHit
			if json.Unmarshal([]byte(result), &hits) == nil {
				status = fmt.Sprintf("✓ Найдено фрагментов: %d", len(hits))
			}
		}
		t.ui.status(status)
	}
	if t.ui.debug && !t.ui.metadataOnly {
		t.ui.status("Результат " + name + ": " + result)
	}
	return result, err
}
