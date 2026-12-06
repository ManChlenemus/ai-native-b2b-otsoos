# Как пользоваться MCP в WSL

Команды выполняются из корня рабочей копии, где есть `cmd/mcp-demo`. Если Go пишет `directory not found`, выполни `git worktree list` и перейди в каталог ветки `chat/mcp-cli`.

## Подготовка

Нужны Go версии из `go.mod` и Docker Desktop с Linux-контейнерами. Для примера используются локальные образы `otsoos/mcp-demo:local` и `otsoos/mcp-time:local`. Если они уже собраны, переходи к списку инструментов. [Команды сборки образов](superpowers/plans/2026-12-06-mcp-config-wsl.md#задача-5-приёмка-в-wsl-с-time-mcp)

```bash
unset DOCKER_CONTEXT
export DOCKER_HOST=unix:///var/run/docker.sock
```

В [примере конфига](../infra/mcp-demo/servers.example.json) у каждого сервера есть `id`, `image` и `command`. `id` входит в полное имя инструмента, `image` задаёт локальный Docker-образ, а `command` — путь к программе внутри контейнера и её аргументы.

## Список и ручной вызов

Ручные команды работают без LiteLLM и ключа Groq.

```bash
go run ./cmd/mcp-demo list --config infra/mcp-demo/servers.example.json
```

Для московского времени вызови `mcp_time__get_current_time` с аргументом `timezone`:

```bash
go run ./cmd/mcp-demo call --config infra/mcp-demo/servers.example.json --args '{"timezone":"Europe/Moscow"}' --trace mcp_time__get_current_time
```

Итоговый JSON с полями `timezone` и `datetime` идёт в `stdout`. Флаг `--trace` показывает обмен JSON-RPC в `stderr`. В строках `[time] client -> server` найди запрос `tools/call` с исходным именем `get_current_time` и аргументом `Europe/Moscow`. Строка `[time] server -> client` с тем же `id` содержит ответ. Флаги `call` ставь перед полным именем инструмента.

Чтобы увидеть ошибку от сервера, передай демо-инструменту длину `0`. В ответе будет `isError: true`, а команда завершится с ненулевым кодом.

```bash
go run ./cmd/mcp-demo call --config infra/mcp-demo/servers.example.json --args '{"length":0}' --trace mcp_demo-b__get_challenge
```

## MCP в обычном чате

Запусти локальный чат с тем же конфигом. Для этого режима нужен работающий LiteLLM с настроенным доступом к модели. [Подготовка шлюза](../README.md#подготовка-на-windows)

```bash
go run ./cmd/agent-shell --backend local --interactive --mcp-config infra/mcp-demo/servers.example.json
```

В чате напиши «Узнай через Time MCP текущее время в Europe/Moscow». Терминал покажет `mcp_time__get_current_time`, когда модель вызовет инструмент. Команда `/debug` включает подробности вызовов, `/exit` завершает чат. После правки MCP-конфига перезапусти CLI, чтобы обновить список инструментов.
