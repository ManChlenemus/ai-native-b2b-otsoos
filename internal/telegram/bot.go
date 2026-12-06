package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"otsoos/internal/cli"
)

type Bot struct {
	Token        string
	AllowedUsers map[int64]bool
	APIURL       string
	HTTP         *http.Client
	Tasks        cli.TaskBackend
	BackendFor   func(int64) cli.TaskBackend
	LocalFor     func(int64) bool
	TaskIDs      map[int64]string
	Local        bool
	UnknownUser  func(int64)
	Offset       int64
}

var ErrPollingConflict = errors.New("другой экземпляр бота получает сообщения с тем же токеном; остановите его на этом или другом компьютере")

type update struct {
	ID      int64 `json:"update_id"`
	Message struct {
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		From struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Text string `json:"text"`
	} `json:"message"`
}

func (b *Bot) call(ctx context.Context, method string, payload any, result any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	base := b.APIURL
	if base == "" {
		base = "https://api.telegram.org"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/bot"+b.Token+"/"+method, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := b.HTTP
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if method == "getUpdates" && resp.StatusCode == http.StatusConflict {
		return ErrPollingConflict
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || !envelope.OK {
		return fmt.Errorf("Telegram %s: HTTP %d: %s", method, resp.StatusCode, envelope.Description)
	}
	if result != nil {
		return json.Unmarshal(envelope.Result, result)
	}
	return nil
}

func (b *Bot) Poll(ctx context.Context) error {
	var updates []update
	if err := b.call(ctx, "getUpdates", map[string]any{"offset": b.Offset, "timeout": 30, "allowed_updates": []string{"message"}}, &updates); err != nil {
		return err
	}
	for _, u := range updates {
		if u.ID < b.Offset {
			continue
		}
		if u.Message.Chat.Type == "private" && !b.AllowedUsers[u.Message.From.ID] && b.UnknownUser != nil {
			b.UnknownUser(u.Message.From.ID)
		}
		if u.Message.Chat.Type == "private" && b.AllowedUsers[u.Message.From.ID] && u.Message.Chat.ID == u.Message.From.ID && strings.TrimSpace(u.Message.Text) != "" {
			if err := b.handle(ctx, u.Message.Chat.ID, u.Message.Text, fmt.Sprintf("tg-%d-%d", u.Message.From.ID, u.ID)); err != nil {
				return err
			}
		}
		b.Offset = u.ID + 1
	}
	return nil
}

func (b *Bot) Handle(ctx context.Context, chatID int64, text string) error {
	return b.handle(ctx, chatID, text, "")
}

func (b *Bot) handle(ctx context.Context, chatID int64, text, requestID string) error {
	backend := b.Tasks
	if b.BackendFor != nil {
		backend = b.BackendFor(chatID)
	}
	local := b.Local
	if b.LocalFor != nil {
		local = b.LocalFor(chatID)
	}
	if backend == nil {
		return fmt.Errorf("task backend is not configured")
	}
	if b.TaskIDs == nil {
		b.TaskIDs = make(map[int64]string)
	}
	text = strings.TrimSpace(text)
	switch {
	case text == "/start":
		return b.send(ctx, chatID, "Привет! Напиши запрос. /resume откроет последний диалог, /new начнёт новый.")
	case text == "/new":
		delete(b.TaskIDs, chatID)
		return b.send(ctx, chatID, "Новый диалог начнётся со следующего сообщения.")
	case text == "/resume":
		tasks, err := backend.ListTasks(ctx)
		if err != nil {
			return err
		}
		if len(tasks) == 0 {
			return b.send(ctx, chatID, "Пока нет сохранённых диалогов.")
		}
		b.TaskIDs[chatID] = tasks[0].TaskID
		return b.send(ctx, chatID, "Продолжаю последний диалог: "+tasks[0].Title)
	case text == "/tasks":
		tasks, err := backend.ListTasks(ctx)
		if err != nil {
			return err
		}
		if len(tasks) == 0 {
			return b.send(ctx, chatID, "Пока нет сохранённых диалогов.")
		}
		var lines []string
		for i, task := range tasks {
			if i == 10 {
				break
			}
			lines = append(lines, task.TaskID+" — "+task.Title)
		}
		return b.send(ctx, chatID, "Диалоги:\n"+strings.Join(lines, "\n"))
	case strings.HasPrefix(text, "/task "):
		if local {
			return b.send(ctx, chatID, "В локальном режиме /task пока недоступен. Используй /new.")
		}
		id := strings.TrimSpace(strings.TrimPrefix(text, "/task "))
		if id == "" || strings.ContainsAny(id, " \r\n\t") {
			return b.send(ctx, chatID, "Укажи один task_id: /task ID")
		}
		if _, err := backend.OpenTask(ctx, id); err != nil {
			return err
		}
		b.TaskIDs[chatID] = id
		return b.send(ctx, chatID, "Продолжаю задачу "+id)
	}
	var answer strings.Builder
	output := cli.ReplyOutput{Text: func(chunk string) error { _, e := answer.WriteString(chunk); return e }}
	var id string
	var err error
	if sender, ok := backend.(interface {
		SendTurnWithRequestID(context.Context, string, string, string, cli.ReplyOutput) (string, error)
	}); ok && requestID != "" {
		id, err = sender.SendTurnWithRequestID(ctx, b.TaskIDs[chatID], text, requestID, output)
	} else {
		id, err = backend.SendTurn(ctx, b.TaskIDs[chatID], text, output)
	}
	if err != nil {
		var failed *cli.JobFailedError
		if errors.As(err, &failed) {
			if sendErr := b.send(ctx, chatID, "Не удалось выполнить этот запрос. Отправь сообщение заново, чтобы повторить попытку."); sendErr != nil {
				return sendErr
			}
			if id != "" {
				b.TaskIDs[chatID] = id
			}
			return nil
		}
		return err
	}
	b.TaskIDs[chatID] = id
	if answer.Len() == 0 {
		return fmt.Errorf("service returned an empty answer")
	}
	return b.send(ctx, chatID, answer.String()+"\n\nЗадача: "+id)
}

func (b *Bot) send(ctx context.Context, chatID int64, text string) error {
	for len(text) > 0 {
		part := text
		if len(part) > 4000 {
			part = part[:4000]
			for !utf8.ValidString(part) {
				part = part[:len(part)-1]
			}
		}
		if err := b.call(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": part}, nil); err != nil {
			return err
		}
		text = text[len(part):]
	}
	return nil
}

// SendReminder uses only the configured owner, never a recipient supplied by the model.
func (b *Bot) SendReminder(ctx context.Context, owner int64, text string) (int64, error) {
	if !b.AllowedUsers[owner] {
		return 0, errors.New("reminder recipient is not allowed")
	}
	var result struct {
		ID int64 `json:"message_id"`
	}
	if err := b.call(ctx, "sendMessage", map[string]any{"chat_id": owner, "text": text}, &result); err != nil {
		return 0, errors.New(strings.ReplaceAll(err.Error(), b.Token, "[redacted]"))
	}
	return result.ID, nil
}

func ParseUserID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("TELEGRAM_ALLOWED_USER_ID must be a positive number")
	}
	return id, nil
}

func ParseUserIDs(value string) (map[int64]bool, error) {
	result := make(map[int64]bool)
	for _, part := range strings.Split(value, ",") {
		id, err := ParseUserID(strings.TrimSpace(part))
		if err != nil {
			return nil, err
		}
		result[id] = true
	}
	return result, nil
}
