package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"otsoos/internal/cli"
	"otsoos/internal/serviceauth"
)

func runServiceChat(ctx context.Context, selectedUser int64) error {
	users, err := serviceauth.AllowedUsers()
	if err != nil {
		return err
	}
	if selectedUser == 0 {
		selectedUser = users[0]
	}
	allowed := false
	for _, id := range users {
		if id == selectedUser {
			allowed = true
		}
	}
	if !allowed {
		return fmt.Errorf("Telegram ID %d отсутствует в TELEGRAM_ALLOWED_USER_IDS", selectedUser)
	}
	master, err := serviceauth.Token()
	if err != nil {
		return err
	}
	backend, err := cli.NewService(serviceauth.LocalURL(), serviceauth.UserToken(master, selectedUser))
	if err != nil {
		return err
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var current string
	for {
		fmt.Fprint(os.Stderr, "ты › ")
		if !scanner.Scan() {
			return scanner.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "", line == "/help":
			if line == "/help" {
				fmt.Println("/resume — выбрать диалог; /new — новый диалог; /exit — выход")
			}
			continue
		case line == "/exit":
			return nil
		case line == "/new":
			current = ""
			fmt.Println("Новый диалог начнётся со следующего сообщения.")
			continue
		case line == "/resume":
			tasks, err := backend.ListTasks(ctx)
			if err != nil {
				return err
			}
			if len(tasks) == 0 {
				fmt.Println("Диалогов пока нет.")
				continue
			}
			for i, t := range tasks {
				fmt.Printf("%d. %s\n", i+1, t.Title)
			}
			fmt.Fprint(os.Stderr, "Номер диалога › ")
			if !scanner.Scan() {
				return scanner.Err()
			}
			n, err := strconv.Atoi(strings.TrimSpace(scanner.Text()))
			if err != nil || n < 1 || n > len(tasks) {
				fmt.Println("Неверный номер.")
				continue
			}
			current = tasks[n-1].TaskID
			history, err := backend.OpenTask(ctx, current)
			if err != nil {
				return err
			}
			for _, turn := range history.Turns {
				fmt.Println("Вы >", turn.UserText)
				if turn.Answer != "" {
					fmt.Println("Агент >", turn.Answer)
				}
			}
			continue
		case strings.HasPrefix(line, "/"):
			fmt.Println("Неизвестная команда; /help — справка.")
			continue
		}
		var answer strings.Builder
		id, err := backend.SendTurn(ctx, current, line, cli.ReplyOutput{Text: func(s string) error { fmt.Print(s); _, e := answer.WriteString(s); return e }, Waiting: func() error { fmt.Fprintln(os.Stderr, "Агент отвечает…"); return nil }})
		if err != nil {
			return err
		}
		current = id
		if answer.Len() > 0 {
			fmt.Println()
		}
	}
}
