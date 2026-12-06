# План подключения MCP к обычному чату CLI в WSL

> **Исполнение.** Использовать Superpowers `executing-plans` или `subagent-driven-development` согласно выбранному способу работы. Чекбоксы отмечают выполнение шагов.

**Цель.** Запустить обычный `agent-shell` с `--mcp-config ./mcp.json` и дать модели возможность вызвать MCP-инструмент, показать его полное имя в терминале и ответить по полученному результату.

**Архитектура.** Вынести чтение конфига, Docker-обмен и формат результата из `mcp-demo` в общий Go-пакет. Чат один раз строит каталог MCP при запуске процесса и добавляет его записи как `agent.Tool` при подготовке каждого хода. Адаптер открывает отдельный контейнер выбранного сервера на каждый вызов.

**Стек.** Go 1.26, `flag`, `encoding/json`, `httptest`, существующие `agent.Tool`, LiteLLM, Moby и MCP `2025-11-25` через `stdio`.

**Спецификация.** [MCP в обычном чате CLI](../specs/2026-12-06-mcp-chat-design.md).

## Общие условия

- База MCP — `61386f6` в `chat/mcp-docker-wsl`. База обычного чата — `6ccb792` в `dev`. Интеграцию вести в отдельном worktree на ветке `chat/mcp-cli`, взяв MCP-ветку за основу и влив локальный `dev` в новую ветку.
- Переиспользовать формат конфига `servers` с полями `id`, `image`, `command` и полное имя `mcp_<id>__<имя инструмента>`. В `parameters` передавать исходную схему объекта `inputSchema`. Полное имя для шлюза состоит из ASCII-букв, цифр, `_`, `-` и занимает до 64 символов.
- Чтение конфига и опрос серверов происходят один раз на процесс `agent-shell` до первого запроса к модели. `/new` и `/chat` сохраняют каталог процесса. Вызов запускает новую сессию выбранного сервера с опросом `initialize` и запросом `tools/call`.
- Для MCP оставить проверенные ограничения песочницы, включая пустой `WorkspaceDir`, временные `/workspace` и `/tmp`, сеть `none`, UID/GID `10001:10001` и ограниченные интервалы обмена и очистки. Штатный `shell` продолжает использовать workspace чата.
- Шлюз получает тот же `tool_call_id`, который прислала модель. Ошибка одного вызова возвращается модели как ошибка инструмента. Ошибка чтения явного конфига завершает запуск. Если недоступны все MCP-серверы, чат предупреждает и продолжает со штатными инструментами.

## Карта файлов

| Файл | Работа |
| --- | --- |
| `sandbox/session.go`, `sandbox/config.go` | При объединении баз сохранить `WorkspaceDir` из `dev` и очистку контейнера и его томов из MCP-ветки. |
| `internal/mcp/config.go`, `internal/mcp/docker.go`, `internal/mcp/result.go` | Перенести общие части разбора конфига, владения Docker-сессией и форматирования результатов. |
| `internal/mcp/catalog.go`, `internal/mcp/catalog_test.go` | Построение каталога средствами существующего `internal/mcpdemo.Client` и вызов записи каталога в отдельной сессии. |
| `cmd/mcp-demo/config_test.go`, `cmd/mcp-demo/catalog.go`, `cmd/mcp-demo/catalog_test.go`, `cmd/mcp-demo/docker.go`, `cmd/mcp-demo/configured_integration_test.go` | Подключить общие функции и сохранить ручной `list` и `call`, флаги и вывод. Перенести `cmd/mcp-demo/config.go` в общий пакет. |
| `infra/mcp-demo/Dockerfile`, `infra/mcp-demo/Dockerfile.dockerignore` | Добавить `internal/mcp` в ограниченный контекст существующего Docker-образа демо. |
| `cmd/agent-shell/mcp.go`, `cmd/agent-shell/mcp_test.go`, `cmd/agent-shell/main.go` | Опция `--mcp-config`, каталог на процесс и адаптер `agent.Tool`. Текущие `visibleTool` и `consoleModel` показывают имя вызова. |
| `cmd/agent-shell/mcp_integration_test.go`, `cmd/agent-shell/main_test.go` | Проверки обычного чата с управляемым шлюзом, настоящим Docker и Time MCP, сохранение сценариев штатного чата. |
| `docs/run.md`, этот план и `docs/superpowers/plans/2026-12-06-mcp-demo-wsl.md` | Команды запуска в WSL, результаты и отметка завершения этапа 5. |

## Что проверить при реализации

- `dev` передаёт папку чата в штатный `shell`. Отдельно инспектировать MCP-контейнер и проверять, что он использует временный `/workspace`. Задачи 1 и 5.
- Пустое значение явного `--mcp-config` должно давать диагностику. Отсутствующий флаг должен запускать обычный путь без опроса MCP. Задача 4.
- Ошибка на последней странице `tools/list` или при удалении контейнера обнаружения исключает весь неполный каталог этого сервера. Задача 3.
- Новый ход, `/new` или `/chat` пересобирает набор инструментов. Проверить, что записи MCP остаются в нём и не запускают повторное обнаружение. Задача 4.
- Некорректное имя, схема или конфликт с уже зарегистрированным именем отсекаются до запроса к шлюзу. Ошибка инструмента сохраняет пару `tool_call` и `role: tool` в истории. Задачи 4 и 5.

## Задача 1. Подготовить базу в отдельном worktree

**Файлы** `sandbox/config.go`, `sandbox/session.go` и файлы, затронутые объединением `dev` с MCP-базой.

- [x] Проверить refs и рабочие деревья. Создать `chat/mcp-cli` от вершины `chat/mcp-docker-wsl`, в которой есть утверждённая спека `61386f6` и этот план, в отдельном worktree под `C:/Users/ygu_i/.codex/worktrees/mcp-cli/_ai-native_b2b_otsoos` и привязать его к чату. Существующие локальные изменения в обоих рабочих деревьях сохраняются на месте.
- [x] В новом worktree выполнить `git merge --no-ff 6ccb792`. В `sandbox/session.go` проверить сочетание двух веток. При непустом `WorkspaceDir` штатная сессия получает bind mount, при пустом — `/workspace` в tmpfs. `Session.RunStream`, `ErrImageNotFound`, удаление анонимных томов и очистка после сбоя запуска сохраняются на объединённой базе.
- [x] Из WSL выполнить `unset DOCKER_CONTEXT`, `export DOCKER_HOST=unix:///var/run/docker.sock` и `go test ./... -count=1`. При сбое базовых тестов сохранить конкретный результат до добавления MCP в чат. `TestShellRoundTrip` сейчас ожидает ровно один инструмент `shell`, хотя актуальный `agent-shell` регистрирует штатные файловые инструменты. При подключении интеграционных тестов в задаче 5 обновить проверку этого теста до фактического контракта штатного набора.

## Задача 2. Переиспользовать конфиг и запуск Docker

**Файлы** `internal/mcp/{config,docker,result}.go`, `cmd/mcp-demo/{config,catalog,docker}.go`, их тесты и оба файла сборки под `infra/mcp-demo`.

**Интерфейсы** `type Server struct { ID string; Image string; Command []string }`, `LoadConfig(path string) ([]Server, error)`, `ParseArguments(value string) (json.RawMessage, error)`, `type Exchange func(context.Context, Server, io.Writer, func(io.Reader, io.Writer) error) error`, `RunDocker` с сигнатурой `Exchange` и `FormatResult(result mcpdemo.CallResult) (string, error)`. Для старого `--docker` общий `RunDockerExchange(ctx context.Context, cfg sandbox.Config, command sandbox.Command, serverID string, exchangeTimeout time.Duration, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error` сохраняет настраиваемый тайм-аут и прежний вывод.

- [x] Перенести существующие проверки конфига в `internal/mcp/config_test.go`, направив их на `LoadConfig` и `ParseArguments`, и добавить `TestFormatResult`. Проверить восьмизначный текст с ведущим нулём, `structuredContent`, смешанный результат и текст причины при `isError: true`. Существующие тесты `cmd/mcp-demo` проверяют CLI, подсказку отсутствующего образа и изоляцию потоков.
- [x] Запустить `go test ./internal/mcp ./cmd/mcp-demo -count=1`. Для новых тестов ожидается отказ сборки до появления общего API.
- [x] Перенести общие функции с сохранением текущих ошибок и лимитов. `RunDocker` использует `sandbox.DefaultConfig()` с образом из `Server` и передаёт `Command` как массив аргументов. `FormatResult` возвращает данные без добавления разделителя строк, который печатает CLI. Для ручного `call` сохранить поиск и вызов в одном контейнере. Обновить Dockerfile и его allowlist, чтобы сборка включала новый пакет.
- [x] Из WSL выполнить `go test ./internal/mcp ./internal/mcpdemo ./cmd/mcp-demo -count=1`, собрать `docker build -f infra/mcp-demo/Dockerfile -t otsoos/mcp-demo:local .` и запустить `MCP_DOCKER_INTEGRATION=1 go test ./cmd/mcp-demo -run '^Test(ConfiguredDockerIntegration|RunDockerDemoIntegration)$' -count=1`. Ожидаются прежние результаты CLI и отсутствие контейнеров после прогонов. Закоммитить перенос.

## Задача 3. Отделить обнаружение инструментов от отдельного вызова

**Файлы** `internal/mcp/catalog.go`, `internal/mcp/catalog_test.go`.

**Интерфейсы** `type Entry struct { Server Server; Tool mcpdemo.ToolDefinition }`, `func (e Entry) Name() string`, `Discover(ctx context.Context, servers []Server, exchange Exchange, stderr io.Writer) ([]Entry, error)`, `Call(ctx context.Context, entry Entry, arguments json.RawMessage, exchange Exchange, stderr io.Writer) (string, error)` и `ErrNoServersReady` для случая, когда ни один сервер не закончил обнаружение штатно.

- [x] Добавить `TestDiscover`. Фиктивные `stdio`-сессии проверяют `initialize`, `notifications/initialized` и `tools/list` с курсором. В сценариях частичного отказа подтвердить порядок, отдельные ID, отсутствие частичного каталога и возврат записей рабочих серверов. При отказе всех ожидать `errors.Is(err, ErrNoServersReady)`. Успешный пустой список считается ответом. При отмене ожидается `context.Canceled` и отсутствие запуска следующих серверов.
- [x] Добавить `TestCall`. Для выбранной записи `demo-b` проверить ровно один запуск `demo-b` и последовательность `initialize`, `notifications/initialized`, `tools/call` с исходным именем `get_challenge` и `{"length":8}`. Проверить отклонение `[]` до запуска, передачу причины `isError: true`, сохранение ошибки JSON-RPC и отсутствие результата при сбое очистки.
- [x] Запустить `go test ./internal/mcp -run '^Test(Discover|Call)$' -count=1`. До реализации ожидаются необъявленные функции.
- [x] Реализовать обнаружение через существующий протокольный клиент. Публиковать записи сервера после полного списка и успешного закрытия сессии. Писать в stderr ID и причину сбоя. `Call` валидирует JSON-объект, открывает только `entry.Server`, инициализирует сессию и вызывает `entry.Tool.Name`. Использовать `FormatResult` внутри обмена и возвращать данные после успешной очистки.
- [x] Запустить `go test ./internal/mcp ./internal/mcpdemo -count=1` и закоммитить каталог и вызов.

## Задача 4. Подключить каталог к обычному чату

**Файлы** `cmd/agent-shell/mcp.go`, `cmd/agent-shell/mcp_test.go`, `cmd/agent-shell/main.go`.

**Интерфейсы** `type mcpChatOptions struct { configPath *string; exchange mcp.Exchange; stderr io.Writer }`. `nil` в `configPath` обозначает отсутствие флага. `loadMCPCatalog(ctx context.Context, options mcpChatOptions) ([]mcp.Entry, error)` владеет загрузкой при старте, а `registerMCPTools(entries []mcp.Entry, builtins []agent.Tool, options mcpChatOptions) []agent.Tool` создаёт адаптеры. Точка входа для запуска с опциями — `runChatWithMCP(ctx context.Context, prompt, profile, sessionID string, singleRound bool, limit, reserve int, input *bufio.Scanner, options mcpChatOptions) error`. Сохранить существующий `runChat` как вход с опциями по умолчанию.

- [x] Добавить `TestLoadMCPCatalog`. Проверить отсутствие флага, явно пустой путь, пропущенный файл, плохой JSON и дублированный ID. Счётчики показывают отсутствие Docker-запусков на этих путях. Проверить обработку частичного отказа, общего предупреждения с пустым каталогом при `ErrNoServersReady` и прерывания, которое возвращается вызывающему CLI.
- [x] Добавить `TestRegisterMCPTools`. Определения `mcp_demo-a__get_challenge` и `mcp_demo-b__get_challenge` содержат исходные описание и `inputSchema`. Проверить пропуск имени с точкой, слишком длинного имени, неподходящей схемы и конфликта со штатным инструментом. В диагностике есть ID сервера или имя пропущенного инструмента. Остальные определения попадают в каталог агента.
- [x] Добавить `TestMCPChatCatalogLifetime` с локальным `httptest`-шлюзом, временным `XDG_CONFIG_HOME` и контролируемым `Exchange`. Подать два запроса, `/new` или `/chat`, ещё один запрос и `/exit`. Проверить наличие определений в каждом обычном запросе и ровно один опрос каждого сервера. Между ходами заменить конфиг через тестовую фикстуру и убедиться, что новый процесс подхватывает новый список. Для невалидного конфига счётчик запросов шлюза остаётся нулевым.
- [x] Запустить `go test ./cmd/agent-shell -run '^Test(LoadMCPCatalog|RegisterMCPTools|MCPChatCatalogLifetime)$' -count=1`. До реализации ожидается отсутствие новых функций.
- [x] В `main.go` добавить `--mcp-config` и учитывать явное присутствие через `flag.Visit`. В `runChatWithMCP` прочитать каталог до цикла смены чатов и передать его `runChatSession`. Внутри логического чата сформировать адаптеры после штатных инструментов и добавлять их при каждой пересборке `runner.Tools` до обёртки `visibleTool`. Реализовать `Definition` и `Execute` через `Entry` и `mcp.Call`. В интерактивном режиме использовать существующую строку `◌ <полное имя>`, в одноразовом — существующий вывод `model -> <имя>` в stderr.
- [x] Запустить `go test ./cmd/agent-shell ./internal/agent ./internal/gateway -count=1`. Убедиться, что проходят сценарии контекста и возобновления истории. Закоммитить интеграцию CLI.

## Задача 5. Проверить чат через шлюз и Time MCP в WSL

**Файлы** `cmd/agent-shell/mcp_integration_test.go`, `cmd/agent-shell/main_test.go`, `docs/run.md`, этот план и общий план MCP.

- [x] Добавить `TestMCPChatRoundTrip` с `httptest`-шлюзом и контролируемым `Exchange`. Проверить `tools` в запросе к `/chat/completions`, сослав модель на `mcp_demo-b__get_challenge` с `{"length":8}`, затем `{"length":0}`. Проверить аргументы, выбранный ID сервера, один вызов на запрос, `role: tool`, исходный `tool_call_id`, статусы `ok` и `error`, следующий вопрос после ошибки и строку с полным именем в выводе настоящего CLI. Отдельно проверить ответ со штатным набором при недоступных MCP-серверах. Использовать временный профиль чата и фиктивный ключ шлюза только в тесте.
- [x] Добавить `TestMCPChatDockerIntegration` под `MCP_DOCKER_INTEGRATION=1`. Соединить локальный управляемый шлюз с реальными образами `otsoos/mcp-demo:local` и `otsoos/mcp-time:local`. На запрос о времени вернуть вызов `mcp_time__get_current_time` с `{"timezone":"Europe/Moscow"}`, а в следующем запросе сверить `tool_call_id`, `timezone` и дату с ответом Time. Через ID контейнеров проверить отдельные сессии обнаружения и вызова, профиль песочницы во время обмена и удаление после успеха и отмены контекста. Для отмены обернуть поток записи в тестовом `Exchange` и отменить контекст после первой успешной записи `initialize` вызова. Добавить резервную очистку только для контейнеров теста.
- [x] В `TestShellRoundTrip` заменить проверку длины `tools` на наличие `shell` и отсутствие имён с `mcp_` в обычном запуске. Оставить проверки фактического вывода команды, кода выхода и ID. Выполнить тесты управляемого шлюза и проверить, что они падают при подмене полного имени или ID в тестовой фикстуре.
- [x] Подготовить WSL и образы. Проверить `go env GOOS`, `test -S /var/run/docker.sock` и `docker info --format '{{.OSType}}/{{.Architecture}}'`. Выполнить команды ниже. Использовать уже проверенный локальный Time-образ с ревизией `e849e7cd19678b358ec1cd0465a74e122b6443c1` или собрать его из этой ревизии по инструкции предыдущего этапа. Зафиксировать ID образа в результатах. [Команды сборки Time MCP](2026-12-06-mcp-config-wsl.md#задача-5-приёмка-в-wsl-с-time-mcp)

```bash
unset DOCKER_CONTEXT
export DOCKER_HOST=unix:///var/run/docker.sock
docker image inspect alpine:3.22 >/dev/null 2>&1 || docker pull alpine:3.22
docker build -f infra/mcp-demo/Dockerfile -t otsoos/mcp-demo:local .
docker image inspect --format '{{.Id}} {{index .Config.Labels "org.opencontainers.image.revision"}}' otsoos/mcp-time:local
go test ./... -count=1
MCP_DOCKER_INTEGRATION=1 SANDBOX_INTEGRATION=1 \
  go test -v -race ./sandbox ./cmd/mcp-demo ./cmd/agent-shell -count=1
```

- [x] Проверить живой шлюз LiteLLM по `http://127.0.0.1:4000/health/readiness` или использовать уже настроенный `LLM_GATEWAY_URL`. Для локального шлюза поднять `docker compose up -d`, если сервис ещё не работает. Взять действующую конфигурацию ключей из среды или `.env`. При отсутствии доступа к живому шлюзу отдельно зафиксировать результат управляемого теста и оставшийся непроверенный прогон с моделью.
- [x] В WSL открыть обычный чат и выполнить проверку Time MCP. `/debug` даёт возможность сверить ответ инструмента с ответом модели. Затем отправить второй обычный вопрос и выйти через `/exit`.

```bash
go run ./cmd/agent-shell --interactive --mcp-config infra/mcp-demo/servers.example.json
```

В чате ввести `/debug`, затем «Через Time MCP узнай текущее время в Europe/Moscow и укажи смещение от UTC». В stderr ожидается строка с `mcp_time__get_current_time`. Результат инструмента содержит `Europe/Moscow` и текущее время с нужным смещением. Итоговый ответ модели передаёт то же время. Для каждого ID контейнера проверить `docker container inspect <id>` и подтвердить отсутствие контейнера после закрытия сессии.

- [x] Повторить `go run ./cmd/mcp-demo list --config infra/mcp-demo/servers.example.json` и ручной вызов `get_challenge` с `--args '{"length":8}'` по полному имени. Ожидать каталог с обеими копиями и восемь цифр. Добавить в `docs/run.md` пример `--mcp-config` для WSL, записать реальные результаты прогона в этот план и отметить этап 5 после успешной приёмки. Закоммитить тесты и документацию.

## Результат приёмки

6 декабря 2026 года в WSL с Go 1.26.5 и Docker Engine `linux/x86_64` прошли `go test ./... -count=1` и `MCP_DOCKER_INTEGRATION=1 SANDBOX_INTEGRATION=1 go test -v -race ./sandbox ./cmd/mcp-demo ./cmd/agent-shell -count=1`.

- Через настроенный LiteLLM обычный интерактивный чат получил `mcp_time__get_current_time`, передал `{"timezone":"Europe/Moscow"}` и показал полное имя в терминале. Time вернул `2026-12-06T23:11:52+03:00`, а модель ответила `23:11:52`, UTC+03:00. Вызов модели и ответ инструмента имели одинаковый `tool_call_id`. Следующий обычный вопрос получил ответ `4`.
- Проверено удаление всех четырёх контейнеров живого прогона по ID. Три контейнера использовались при обнаружении и один — для фактического вызова Time. Использован `otsoos/mcp-time:local` из ревизии `e849e7cd19678b358ec1cd0465a74e122b6443c1` с ID `sha256:fd344e52b286ad7159537fd0695297a0137ae172b7da9c97cb9ac7d3d8c23c0c`.
- Управляемый шлюз проверил каталог на нескольких ходах и после `/new`, исходные аргументы и `tool_call_id`, ответ демо длиной 8, ошибку при 0 и продолжение чата. Docker-тест с Time проверил результат, профиль изоляции и очистку после успешного вызова и отмены.
- При проверке стандартного завершения `SIGTERM` обнаружилось, что сигнал прерывал процесс до очистки контейнера. После подключения его к контексту CLI повторный прогон завершился с кодом 1 и подтвердил удаление тестового контейнера. Ручные `mcp-demo list` и `call` с тем же конфигом также прошли.
