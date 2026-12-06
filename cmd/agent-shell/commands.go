package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var errSwitchChat = errors.New("switch chat")

func chatNames() ([]string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(base, "otsoos", "agent-shell", "sessions", "*.name"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var name string
		if err := json.Unmarshal(data, &name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func chatCommand(line, current string) (string, error) {
	command, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)
	switch command {
	case "/help":
		fmt.Println("/new ИМЯ — новый чат; /chat ИМЯ — открыть чат; /chats — список; /remember КЛЮЧ ТЕКСТ — сохранить или исправить факт; /facts — память; /forget КЛЮЧ — удалить факт; /retry — повторить незавершённый запрос; /debug — подробности инструментов; /exit — выход")
	case "/chat", "/new":
		if arg == "" && command == "/chat" {
			fmt.Println("Текущий чат:", current)
			return "", nil
		}
		if arg == "" {
			arg = "chat-" + time.Now().Format("20060102-150405.000000000")
		}
		if command == "/new" {
			names, err := chatNames()
			if err != nil {
				return "", err
			}
			for _, name := range names {
				if name == arg {
					return "", fmt.Errorf("чат уже существует; открой его через /chat %s", arg)
				}
			}
		}
		// Probe the destination before releasing the active chat.
		if arg != current {
			session, _, err := openSession(arg)
			if err != nil {
				return "", err
			}
			session.lock.Close()
			return arg, nil
		}
	case "/chats":
		names, err := chatNames()
		if err != nil {
			return "", err
		}
		for _, name := range names {
			mark := ""
			if name == current {
				mark = " *"
			}
			fmt.Println(name + mark)
		}
	case "/remember":
		key, text, _ := strings.Cut(arg, " ")
		if key == "" || strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("используй /remember КЛЮЧ ТЕКСТ")
		}
		if _, err := userFacts(key, "", strings.TrimSpace(text)); err != nil {
			return "", err
		}
		fmt.Println("✓ Факт сохранён.")
	case "/forget":
		if arg == "" {
			return "", fmt.Errorf("используй /forget КЛЮЧ")
		}
		if _, err := userFacts("", arg, ""); err != nil {
			return "", err
		}
		fmt.Println("✓ Факт удалён.")
	case "/facts":
		facts, err := userFacts("", "", "")
		if err != nil {
			return "", err
		}
		if len(facts) == 0 {
			fmt.Println("Память пуста.")
		}
		for _, f := range facts {
			fmt.Printf("%s: %s\n", f.Key, f.Text)
		}
	default:
		return "", fmt.Errorf("неизвестная команда; введи /help")
	}
	return "", nil
}
