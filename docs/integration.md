# Контракт для Джорджа и Вовы

Общий Go-модуль — otsoos. Ядро вызывается как Go-пакет. HTTP-сервис задач ещё предстоит подключить. Порт 4000 принадлежит LiteLLM.

## Джордж

CLI передаёт текст исполнителю и показывает ответ. Минимальный вызов внутри общего модуля:

```go
client, err := gateway.NewFromEnv()
if err != nil { /* обработайте ошибку конфигурации */ }
runner := agent.Agent{Model: client, Tools: tools} // []agent.Tool
history = append(history, agent.Message{Role: "user", Content: text})
history, err := runner.Run(ctx, history)
// При err == nil ответ — history[len(history)-1].Content.
```

Импорты — otsoos/internal/agent и otsoos/internal/gateway. NewFromEnv читает LLM_GATEWAY_URL и LLM_GATEWAY_KEY из окружения, затем из .env в текущей папке. По умолчанию используется http://127.0.0.1:4000/v1, для которого допустим LITELLM_MASTER_KEY из локальной конфигурации.

MCP, поиск, календарь и умный дом реализуют agent.Tool:

```go
type Tool interface {
    Definition() agent.Definition
    Execute(context.Context, json.RawMessage) (string, error)
}
```

Definition содержит Type = "function", имя, описание и JSON Schema аргументов в Function. Для MCP используйте имена с префиксом сервера. Execute проверяет аргументы и возвращает данные строкой либо ошибку. Ядро формирует role=tool с исходным tool_call_id. Инструменты регистрируются в runner.Tools перед Run. Для наблюдаемости точки подключения — Model.Complete и Tool.Execute.

## Вова

Shell реализует тот же agent.Tool. Execute разбирает команду, профиль ОС и рабочий каталог, запускает твой исполнитель и возвращает JSON-строку со stdout, stderr, exit_code, timed_out и truncated. Ненулевой код команды сохраняйте в результате, ошибки запуска возвращайте как error.

Контейнером управляет хостовый Go-код. Подходит непривилегированный пользователь, корневая ФС read-only и запись в workspace. Shell и файловые инструменты должны видеть один workspace. Ключи шлюза и Docker socket остаются у хостового исполнителя. Отмена ctx должна останавливать весь запуск.

Песочница может иметь собственный go.mod. Её публичный API оставьте независимым от ядра, а адаптер agent.Tool разместите в общем модуле. Внешний модуль не сможет импортировать internal-пакеты ядра.

История — []agent.Message. Run возвращает накопленную историю вместе с ошибкой. Сохраняйте доступную историю и при ошибке, однако перед следующим запросом устраните незавершённые пары tool_calls/tool. Ходы одной задачи выполняйте последовательно. Память и compaction подключайте перед Run. Модельное сжатие проходит через шлюз. Модель эмбеддингов ещё требуется согласовать.
