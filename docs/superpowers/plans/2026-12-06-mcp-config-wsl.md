# План реализации MCP-серверов из конфигурации в WSL

> **Исполнение.** Использовать Superpowers `executing-plans` или `subagent-driven-development` согласно выбранному способу работы. Чекбоксы отмечают выполнение шагов.

**Цель.** Из WSL получить список инструментов нескольких локальных MCP-серверов и вручную вызвать выбранный инструмент по полному имени с JSON-аргументами.

**Архитектура.** `cmd/mcp-demo` разбирает конфиг и последовательно открывает отдельную Docker-сессию на сервер. Общий клиент на базе `internal/mcpdemo` договаривается о версии, читает каталог и вызывает инструмент в той же сессии. `sandbox.Session.RunStream` обслуживает `stdio`, а вызывающий код удаляет принадлежащий ему контейнер.

**Стек.** Go 1.26, `encoding/json`, `flag`, существующий Moby-клиент, Linux Docker Engine из WSL и MCP `2025-11-25`.

**Спецификация.** [MCP-серверы из конфигурации](../specs/2026-12-06-mcp-config-design.md).

## Общие условия

- База — `chat/mcp-docker-wsl` с утверждённой спекой в `f627bb9`. В `dev` на `6ccb792` уже есть возможность смонтировать проект в `/workspace`. Если при реализации эту ветку объединят с `dev`, для новых команд `WorkspaceDir` оставлять пустым. Работа с текущими ветками и незакоммиченными правками должна сохранять существующие локальные изменения.
- `list --config <путь> [--trace]` и `call --config <путь> [--args <объект>] [--trace] <полное-имя>`. Флаги `call` идут перед именем. `--args` по умолчанию передаёт `{}`. Полное имя имеет формат `mcp_<id>__<имя инструмента>`.
- Песочница использует заранее подготовленный Linux-образ, рабочие tmpfs, пользователя `10001:10001`, корневую ФС только для чтения и сеть `none`. `command` выполняется без оболочки, с массивом аргументов. В конфиге поля `servers`, `id`, `image` и `command`.
- Лимиты запуска и attach — по 15 с, обмена — 15 с для серверов из конфига и 5 с для исходного демо. На выход exec отводится 2 с в `RunStream`, на удаление — 10 с. Максимальный входящий кадр MCP — 8 МиБ вместе с переводом строки. Один экземпляр контейнера на сервер за прогон CLI, обход последовательный.
- Stdout предназначен для имён или результата. Диагностика и `--trace` идут в stderr. Демо с `--length`, `--docker`, `--trace` и серверный режим `serve` продолжают работать. Этап подключения к чату `cmd/agent-shell` идёт после этой работы.

## Файлы

| Файл | Задача |
| --- | --- |
| `internal/mcpdemo/client.go`, `wire.go`, `client_test.go` | Общий протокольный клиент, перелистывание каталога, вызов и трассировка. Существующий `RunClient` использует тот же клиент для демо. |
| `cmd/mcp-demo/config.go`, `config_test.go` | Разбор и проверка файла конфигурации и JSON-аргументов. |
| `cmd/mcp-demo/docker.go` | Общий жизненный цикл Docker-сессии для старого демо и серверов из конфига. |
| `cmd/mcp-demo/catalog.go`, `catalog_test.go` | Обход серверов, каталог полных имён, маршрутизация, обработка частичных сбоев и вывод результата. |
| `cmd/mcp-demo/main.go`, `main_test.go` | Подкоманды `list` и `call`, разбор флагов и сигналы. |
| `cmd/mcp-demo/configured_integration_test.go` | Проверка настоящих контейнеров, отмены и отсутствующего образа в WSL. |
| `infra/mcp-demo/servers.example.json` | Общий пример для двух демо-серверов и Time MCP из утверждённой спеки. |
| Этот план и `docs/superpowers/plans/2026-12-06-mcp-demo-wsl.md` | Запись результатов WSL и отметка этапа 4 после приёмки. |

## Что проверить особенно внимательно

- Вторая страница `tools/list` оборвалась или повторила курсор. Каталог этого сервера не попадает в вывод, а проверка следующих серверов продолжается. Задачи 1 и 3.
- Выбранный инструмент вернул ошибку после отправки `tools/call`. Следующий сервер не получает повторный вызов. Задача 3.
- RPC-вызов успешен, но завершение exec или удаление контейнера вернуло ошибку. В stdout результата нет. Задачи 3 и 4.
- Строгое чтение конфига и аргументов отклоняет второй JSON-документ и `null`. Ошибка видна до создания контейнера. Задачи 2 и 3.
- Корректный пустой список считается успешным. `structuredContent`, ведущий ноль в коде и нетекстовый результат отображаются по разным правилам. Задача 3.

## Задача 1. Общий MCP-клиент для одной stdio-сессии

**Файлы** `internal/mcpdemo/client.go`, `internal/mcpdemo/wire.go`, `internal/mcpdemo/client_test.go`.

**Интерфейсы** `NewClient(in io.Reader, out io.Writer, trace io.Writer, serverID string) *Client`, `(*Client).Initialize() (string, error)`, `(*Client).ListTools() ([]ToolDefinition, error)` и `(*Client).CallTool(name string, arguments json.RawMessage) (CallResult, error)`. `ToolDefinition` содержит `Name`, `Description` и `InputSchema`. `CallResult` содержит `Content []json.RawMessage`, `StructuredContent json.RawMessage`, `IsError bool` и `Raw json.RawMessage` с полным `result`.

- [x] Добавить `TestClientListToolsPages`. Имитатор MCP ожидает `initialize` с `2025-11-25`, уведомление без ID, `tools/list` без курсора и второй `tools/list` с переданным сервером `nextCursor`. Проверить порядок двух инструментов, отдельные ID запросов, сохранение `inputSchema` и отсутствие ошибки на пустом `tools: []`. В подслучаях повторного курсора, повторного имени инструмента и ответа второй страницы без массива `tools` ожидать ошибку и отсутствие частичного каталога.
- [x] Добавить `TestClientCallToolResults`. Проверить исходное имя `get_current_time`, объект `{"timezone":"Europe/Moscow"}`, одновременное получение текста и `structuredContent`, сохранение нетекстового блока в `Raw` и `isError: true` как свойство ответа. Отдельно проверить ошибку JSON-RPC с кодом и сообщением. При включённой трассе проверить ID сервера и JSON обеих сторон. Существующие `TestRunClient` и `TestRunClientFailures` проверяют демо, в том числе совпадение ID ответов, ведущие нули и ответы на `ping`.
- [x] Запустить `go test ./internal/mcpdemo -run '^TestClient(ListToolsPages|CallToolResults)$' -count=1`. До реализации ожидается ошибка сборки с ещё не объявленным `NewClient`.
- [x] Вынести общий клиент из `RunClient`. Сохранить существующие `wire`, обработку входящих уведомлений и `ping`, проверку протокола и ответов. Счётчик ID принадлежит сессии и начинается с 1. `Initialize` отправляет `notifications/initialized` после проверки ответа. `ListTools` передаёт курсор обратно без изменения, возвращает инструменты только после последней страницы и останавливается при повторном курсоре или имени. `CallTool` сохраняет исходный JSON результата, а ошибку транспорта или JSON-RPC возвращает через `error`. `RunClient` сохраняет свою сигнатуру и проверку результата `get_challenge`. Для пустого `serverID` оставить старый формат трассы, для заданного добавить префикс `[<id>]` к каждой строке.
- [x] Запустить `go test ./internal/mcpdemo -count=1`. Ожидать `ok`, в том числе для существующего сервера и демо-клиента. Закоммитить протокольный клиент и его тесты.

## Задача 2. Чтение конфига и аргументов до Docker

**Файлы** `cmd/mcp-demo/config.go`, `cmd/mcp-demo/config_test.go`, `infra/mcp-demo/servers.example.json`.

**Интерфейсы** `type configuredServer struct { ID string; Image string; Command []string }` с JSON-именами `id`, `image`, `command`. `loadServerConfig(path string) ([]configuredServer, error)` сохраняет порядок. `parseCallArguments(value string) (json.RawMessage, error)` принимает один JSON-объект.

- [x] Добавить `TestLoadServerConfig`. Проверить пример из спеки и порядок `demo-a`, `demo-b`, `time`. В отрицательных подслучаях проверить отсутствие файла, синтаксическую ошибку, второй JSON-документ, `null` вместо конфига, неправильный тип, пустой `servers`, пустой `image`, пустой `command`, относительный исполняемый путь, `Demo_A`, `-time`, повтор `demo-a` и неизвестные поля на обоих уровнях. Ошибка называет файл и поле, индекс или ID, доступные для этого случая.
- [x] Добавить `TestParseCallArguments`. `{}`, `{"length":0}` и `{"timezone":"Europe/Moscow"}` проходят. `null`, `[]`, `8`, `{"length":}`, `{ } { }` и пустая строка отклоняются. Дефолт `{}` задаёт разбор флага.
- [x] Запустить `go test ./cmd/mcp-demo -run '^Test(LoadServerConfig|ParseCallArguments)$' -count=1`. До реализации ожидаются ошибки сборки с необъявленными функциями.
- [x] Реализовать разбор. Для конфига использовать `json.Decoder` с отклонением неизвестных полей и проверкой EOF после первого объекта. Проверить ID по `^[a-z0-9][a-z0-9-]*$`, уникальность, непустой образ и абсолютный POSIX-путь первого элемента `command` через `path.IsAbs`. Передавать массив аргументов Docker без склейки. Для JSON-аргументов проверять синтаксис и тип верхнего уровня, сохраняя объект для отправки без числовых преобразований.
- [x] Добавить `infra/mcp-demo/servers.example.json` с тремя записями из спеки. Для Time указать тег `otsoos/mcp-time:local` и команду `["/app/.venv/bin/mcp-server-time", "--local-timezone", "UTC"]`. Целевой тест читает тот же файл, который используется в приёмке WSL.
- [x] Запустить команду из красного шага и `go test ./cmd/mcp-demo -count=1`. Ожидать `ok`. Закоммитить конфиг, тесты и пример.

## Задача 3. Каталог, маршрутизация и CLI

**Файлы** `cmd/mcp-demo/catalog.go`, `cmd/mcp-demo/catalog_test.go`. До подключения реального Docker используется тестовый исполнитель.

**Интерфейсы** `type configuredExchange func(ctx context.Context, server configuredServer, stderr io.Writer, exchange func(fromServer io.Reader, toServer io.Writer) error) error`. `runConfiguredCommand(ctx context.Context, args []string, launch configuredExchange, stdout io.Writer, stderr io.Writer) error` получает аргументы начиная с `list` или `call`. `runCatalog(ctx context.Context, servers []configuredServer, toolName string, arguments json.RawMessage, trace bool, launch configuredExchange, stdout io.Writer, stderr io.Writer) error` использует пустое `toolName` для операции `list`. Пустое имя для `call` отклоняется при разборе команды.

- [x] Добавить `TestRunConfiguredCommandValidation`. Фиктивный `launch` считает обращения. Проверить ноль запусков при отсутствии `--config`, повторном ID, ошибке аргументов и неверном числе позиционных аргументов. Проверить допустимые флаги отдельно для каждой команды и успешный `--help`. Для `call` без `--args` проверить переданный объект `{}`.
- [x] Добавить `TestRunCatalogList`. Два демо возвращают `get_challenge`. Проверить порядок `mcp_demo-a__get_challenge\nmcp_demo-b__get_challenge\n`, успех с одним отказавшим сервером и его ID в stderr, корректный пустой список, ненулевой статус при отказе всех и отсутствие имён частично прочитанного или нештатно завершившегося сервера.
- [x] Добавить `TestRunCatalogCall`. Запросить `mcp_demo-b__get_challenge` с `{"length":8}` после недоступного сервера и рабочей первой копии. Фикстуры записывают RPC по ID сервера. Проверить единственный `tools/call` у `demo-b` с исходным именем, правильными аргументами и текстом `07319045` в stdout. Проверить отсутствие вызова для неизвестного имени. В подслучаях `isError: true`, ошибки RPC и отказа при удалении после успешного вызова проверить ненулевой статус, пустой stdout, причину с полным именем и ноль повторных вызовов. При отмене проверить, что следующий сервер не запускается.
- [x] Добавить `TestRunCatalogResultOutput`. Для одновременного текста и `structuredContent` ожидать один JSON-объект в stdout, для двух текстовых блоков их текст по порядку, для смешанных и нетекстовых блоков полный JSON `result`. Диагностика и трасса остаются в stderr.
- [x] Запустить `go test ./cmd/mcp-demo -run '^Test(RunConfiguredCommandValidation|RunCatalog)' -count=1`. До реализации ожидается ошибка сборки с ещё не объявленным `runConfiguredCommand` или `runCatalog`.
- [x] В `runConfiguredCommand` выделить отдельные `flag.FlagSet` для `list` и `call`. Проверить флаги, JSON-аргументы и весь файл до вызова `runCatalog`. Поддержку подкоманд в `main.go` подключить вместе с Docker-исполнителем в задаче 4.
- [x] В `runCatalog` открывать серверы по очереди. В callback одного `launch` инициализировать клиент, получить полный список, сопоставить каждое имя с парой ID сервера и исходного имени. Для `call` при совпадении отметить выбранный сервер до отправки единственного `tools/call`. После выбора не пытаться вызвать другой инструмент при сбое. Для `list` добавить имена в вывод только после успешного возврата `launch`. Пустой список даёт успешный сервер. Для `call` печатать результат только после успешного обмена и завершения `launch`. Учитывать ошибку записи в stdout. При отказе до выбора печатать ID сервера и продолжать, при отмене завершать обход.
- [x] Запустить тесты этой задачи с фиктивным исполнителем. Ожидать `ok`. Перед коммитом подключить реальную точку входа в задаче 4.

## Задача 4. Подключение Docker и проверка очистки

**Файлы** `cmd/mcp-demo/docker.go`, `cmd/mcp-demo/main.go`, `cmd/mcp-demo/configured_integration_test.go`. Использовать `cmd/mcp-demo/docker_integration_test.go` как ориентир для чтения ID и `ContainerInspect`.

**Интерфейсы** `runDockerExchange(ctx context.Context, cfg sandbox.Config, command sandbox.Command, serverID string, exchangeTimeout time.Duration, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error` владеет контейнером. `runConfiguredDocker(ctx context.Context, server configuredServer, stderr io.Writer, exchange func(io.Reader, io.Writer) error) error` реализует `configuredExchange`. Сигнатура `runDockerDemo` сохраняется.

- [x] Добавить `TestConfiguredDockerIntegration` под `MCP_DOCKER_INTEGRATION=1`. Проверить `call` с настоящим `otsoos/mcp-demo:local` и второй копией сервера, успех после отсутствующего первого образа, отказ для `length: 0` и конфиг только с отсутствующим образом. Проверить отсутствие контейнера уже при первой записи результата в stdout и `NotFound` по всем ID из stderr после каждого прогона. Для отмены использовать отдельную фикстуру с зависающей командой, дождаться ID контейнера, осмотреть профиль песочницы и отменить контекст. Ожидать `context.Canceled`, пустой stdout, отсутствие запуска следующих серверов и `NotFound` после отмены. Добавить резервную очистку в `t.Cleanup` только по ID контейнеров теста.
- [x] Запустить `MCP_DOCKER_INTEGRATION=1 go test ./cmd/mcp-demo -run '^TestConfiguredDockerIntegration$' -count=1` в WSL с готовым демо-образом. Тест вызывает обычную точку входа `run`. До реализации ожидается отказ первого вызова с неизвестной подкомандой `call`.
- [x] Вынести жизненный цикл из `runDockerDemo` в `runDockerExchange`, переиспользовав тайм-ауты и отмену на `SIGPIPE`. Вызвать `sandbox.Create`, показать ID созданного контейнера, вызвать `RunStream`, закрыть контейнер через `context.WithTimeout(context.WithoutCancel(ctx), dockerRemoveTimeout)`. Вернуть ошибку, объединяя ошибку обмена, код exec и сбой очистки. В stderr печатать ограниченный stderr процесса и предупреждение о лимите, сохраняя ID сервера. Диагностика удаления содержит ID контейнера. Для старого демо сохранить прежний вывод и подсказку сборки, для нового запуска отсутствующий образ обозначить его именем и `sandbox.ErrImageNotFound`.
- [x] В `runConfiguredDocker` взять `sandbox.DefaultConfig`, подставить `server.Image` и передать `sandbox.Command{Args: server.Command}`. В `main.go` распознать `list` и `call` и передать их в `runConfiguredCommand` с реальным исполнителем и контекстом `SIGINT`/`SIGTERM`. Старый путь `--docker` использует общий жизненный цикл со своим демо-обменом и печатает код только при успехе.
- [x] Пересобрать демо-образ и выполнить `go test ./... -count=1` и `MCP_DOCKER_INTEGRATION=1 go test -v -race ./sandbox ./cmd/mcp-demo -count=1` из WSL. Ожидать `ok` и строки `PASS` у `TestRunStreamIntegration`, `TestRunDockerDemoIntegration` и `TestConfiguredDockerIntegration`. Закоммитить маршрутизацию, CLI, Docker-исполнитель и их тесты.

## Задача 5. Приёмка в WSL с Time MCP

**Файлы** `infra/mcp-demo/servers.example.json`, этот план и [общий план, этап 4](2026-12-06-mcp-demo-wsl.md#этап-4-другие-локальные-серверы-из-явной-конфигурации). Проверки выполняются из корня репозитория в Linux-терминале WSL. Демо- и Time-образы собираются до запуска команд. Time поддерживает `stdio` и согласование `2025-11-25`. [Документация Time MCP](https://github.com/modelcontextprotocol/servers/blob/main/src/time/README.md) · [Dockerfile Time MCP](https://github.com/modelcontextprotocol/servers/blob/main/src/time/Dockerfile)

- [x] Проверить среду и подготовить артефакты. Для Time зафиксировать полный upstream SHA, с которым проходила приёмка, и записать его в результат вместе с ID собранного образа. Проверить запуск `tail` и исполняемый файл под UID/GID песочницы. Если эта ревизия меняет путь, исправить пример и повторить прогон с теми же ограничениями песочницы.

```bash
unset DOCKER_CONTEXT
export DOCKER_HOST=unix:///var/run/docker.sock
go version
go env GOOS
test -S /var/run/docker.sock
docker info --format '{{.OSType}}/{{.Architecture}}'

mcp_accept_dir=$(mktemp -d)
docker build -f infra/mcp-demo/Dockerfile -t otsoos/mcp-demo:local .
mcp_time_rev=e849e7cd19678b358ec1cd0465a74e122b6443c1
git init "$mcp_accept_dir/upstream"
git -C "$mcp_accept_dir/upstream" fetch --depth 1 https://github.com/modelcontextprotocol/servers.git "$mcp_time_rev"
git -C "$mcp_accept_dir/upstream" checkout --detach FETCH_HEAD
docker build --label "org.opencontainers.image.revision=$mcp_time_rev" \
  -t otsoos/mcp-time:local "$mcp_accept_dir/upstream/src/time"
docker image inspect --format '{{.Id}} {{index .Config.Labels "org.opencontainers.image.revision"}}' otsoos/mcp-time:local
docker run --rm --network none --read-only --user 10001:10001 --entrypoint /bin/sh \
  otsoos/mcp-time:local -ec 'command -v tail && test -x /app/.venv/bin/mcp-server-time'
go build -o "$mcp_accept_dir/mcp-demo" ./cmd/mcp-demo
mcp_bin="$mcp_accept_dir/mcp-demo"
mcp_config=infra/mcp-demo/servers.example.json
```

- [x] Выполнить следующие запуски и сохранить по каждому stdout, stderr и код выхода. Проверить инициализацию, `tools/list` и `tools/call` по отдельным JSON-строкам трассы.

| Запуск | Критерий |
| --- | --- |
| `"$mcp_bin" list --config "$mcp_config" --trace` | Статус 0. В списке `mcp_demo-a__get_challenge`, `mcp_demo-b__get_challenge` и `mcp_time__get_current_time`. Трасса показывает `initialize` и `tools/list` у каждого сервера. |
| `"$mcp_bin" call --config "$mcp_config" --args '{"length":8}' --trace mcp_demo-a__get_challenge` и такой же вызов `mcp_demo-b__get_challenge` | Каждый прогон даёт статус 0 и восемь цифр. Ровно один `tools/call` у нужного ID со значением `length: 8` и исходным именем `get_challenge`. Код совпадает с текстом ответа на тот же RPC ID. |
| `"$mcp_bin" call --config "$mcp_config" --args '{"length":0}' --trace mcp_demo-b__get_challenge` | Ненулевой статус, stdout пуст, в трассе `length: 0` и `isError: true`, в диагностике причина и полное имя. |
| `"$mcp_bin" call --config "$mcp_config" --args '{"timezone":"Europe/Moscow"}' --trace mcp_time__get_current_time` | Статус 0. `initialize` согласовал `2025-11-25`. Ровно один `tools/call` у `time` с `get_current_time` и `Europe/Moscow`. Stdout — JSON из `structuredContent` с `timezone: "Europe/Moscow"` и `datetime` с правильным текущим местным временем. Сопоставить с `TZ=Europe/Moscow date -Iseconds` в WSL с учётом времени запуска. |
| Добавить первым в копии примера `id: "missing"` с заведомо отсутствующим локальным образом. Выполнить `list` и вызов Time с этой копией, затем `list` с одним `missing`. | Первые две команды успешны с диагностикой `[missing]`. Конфиг только с `missing` даёт ненулевой статус и пустой stdout. Проверить через `docker image inspect`, что тег отсутствует, до запуска. |
| Повторить `demo-a` в копии конфига, передать `--args '[]'` с обычным конфигом, затем отдельно запросить `mcp_demo-b__unknown` с `--trace`. | Первые две команды завершаются до появления ID контейнера, третья выдаёт ошибку неизвестного имени и ни одного `tools/call`. |
| В конфиге одного демо заменить команду на JSON-массив `["/bin/sh","-c","exec sleep 60"]`, выполнить `list` в переднем плане, нажать Ctrl+C сразу после сообщения с ID. | Ненулевой статус, прерванный обмен и `NotFound` по этому ID после завершения. Управляемая отмена из `TestConfiguredDockerIntegration` отдельно проверяет тот же путь без ручного тайминга. |
| `"$mcp_bin"`, `"$mcp_bin" --docker`, `"$mcp_bin" --docker --length 8 --trace`, `"$mcp_bin" --docker --length 0 --trace` | Первые три команды возвращают 6, 6 и 8 цифр. Последняя передаёт `0` и возвращает диагностируемую ошибку прежнего демо. |

- [x] Сверить по каждому ID из `Контейнер MCP` точный результат `docker container inspect <ID>`. Ожидается отсутствие контейнера, подтверждённое также интеграционными тестами через `errdefs.IsNotFound`. Любая другая ошибка Docker требует проверки. Для активной сессии проверить сеть `none`, только временные `/workspace` и `/tmp`, пользователя `10001:10001` и отсутствие bind mounts.
- [x] С зафиксированными образами повторить `go test ./... -count=1` и `MCP_DOCKER_INTEGRATION=1 go test -race ./sandbox ./cmd/mcp-demo -count=1`. Записать среду WSL, ревизию Time, ID образа, результаты по матрице и точные команды. Отметить этап 4 в общем плане после успешной приёмки и закоммитить запись результатов.

## Результат приёмки

6 декабря 2026 года в WSL с Go 1.26.5 и Docker Engine `linux/x86_64` пройдены `go test ./... -count=1` и `MCP_DOCKER_INTEGRATION=1 go test -v -race ./sandbox ./cmd/mcp-demo -count=1`. В Docker-прогоне прошли `TestRunStreamIntegration`, `TestRunDockerDemoIntegration` и `TestConfiguredDockerIntegration`, включая медленную инициализацию и отмену.

- `list` обнаружил пять инструментов от трёх серверов. Две копии `get_challenge` отдали по восемь цифр, трасса подтвердила точный ID адресата и исходное MCP-имя. При `length: 0` инструмент вернул `isError: true`, команда завершилась с кодом 1 и пустым stdout.
- Time MCP согласовал `2025-11-25` и вернул `{"timezone":"Europe/Moscow","datetime":"2026-12-06T22:32:27+03:00","day_of_week":"Sunday","is_dst":false}`. Ревизия Time — `e849e7cd19678b358ec1cd0465a74e122b6443c1`, ID локального образа `otsoos/mcp-time:local` — `sha256:fd344e52b286ad7159537fd0695297a0137ae172b7da9c97cb9ac7d3d8c23c0c`. [Исходники Time MCP](https://github.com/modelcontextprotocol/servers/tree/e849e7cd19678b358ec1cd0465a74e122b6443c1/src/time)
- При отсутствии одного образа `list` и вызов Time завершились успешно с диагностикой по ID отсутствующего сервера. Конфиг с единственным отсутствующим образом, повтор ID, неверные JSON-аргументы и неизвестное полное имя дали код 1. Для неизвестного имени ни одному инструменту не отправили `tools/call`.
- Подтверждено удаление всех 24 контейнеров по их ID, в том числе после SIGINT. Во время обмена отдельно проверены непривилегированный пользователь, сеть `none`, корень только для чтения, tmpfs и отсутствие bind mounts. Четыре исходных прогона демо сохранили прежнее поведение.

При первой приёмке ответ Time на `initialize` однажды занял больше 5 с. Для серверов из конфига установлен предел обмена 15 с и добавлен тест с задержкой 6 с. Дополнительные проверки покрывают непрозрачный пустой курсор, крупный бинарный результат, ограничение кадра и удаление анонимных томов. В старой тестовой фикстуре отключена задержка завершения дочернего процесса, которую вносит race-рантайм. Тайм-ауты прежней команды демо сохранены.
