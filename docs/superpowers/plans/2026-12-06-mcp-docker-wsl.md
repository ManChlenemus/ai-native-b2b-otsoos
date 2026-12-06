# MCP Demo in the Docker Sandbox Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Запустить клиент из WSL и сервер `get_challenge` внутри одноразовой Docker-песочницы, сохранив демонстрацию обмена и подтверждая удаление контейнера после каждого прогона.

**Architecture:** Dockerfile собирает существующий Go-бинарник. Флаг `--docker` использует локальный образ и создаёт одну `sandbox.Session`. Потоковый метод песочницы обслуживает exec и разделяет его вывод. CLI владеет сессией и удаляет контейнер до публикации результата.

**Tech Stack:** WSL Linux, Go 1.26 из `go.mod`, Docker Engine по локальному Unix-сокету, Moby client v0.6.3 и API v1.57.0 из текущего модуля, финальный образ `alpine:3.22`, MCP `2025-11-25` по `stdio`.

**Spec:** [MCP-демо в Docker-песочнице](../specs/2026-12-06-mcp-docker-design.md)

## Общие требования

- Начать реализацию от коммитов готового WSL-демо `codex/mcp-demo-wsl` в изолированной ветке. План и утверждённую спеку перенести вместе с изменениями. Go и Docker запускать из WSL, а коммиты в текущем типе Windows-worktree делать через Git хоста.
- Образ собирается отдельной командой `docker build -f infra/mcp-demo/Dockerfile -t otsoos/mcp-demo:local .`. Docker-режим использует только этот готовый локальный образ. Контейнер запускает `/usr/local/bin/mcp-demo serve`.
- Один временный контейнер на прогон. Использовать `sandbox.DefaultConfig()` с образом демо и интервалом подготовки, сохранив профиль POSIX, пользователя `10001:10001`, read-only rootfs, рабочие tmpfs, `NetworkMode: none` и действующие ограничения ресурсов.
- В Docker-режиме `--length` по умолчанию 6. Запрос с `0` доходит до сервера. Краткие шаги и `--trace` идут в stderr, проверочный код — в stdout после успешного выхода exec и удаления контейнера.
- Установить интервалы для Docker-режима. До 15 с на создание и запуск контейнера, до 15 с на создание и подключение exec, 5 с на MCP-обмен с момента подключения, до 2 с на штатное завершение exec и до 10 с на удаление контейнера. Последний отсчёт использует собственный контекст, независимый от отмены прогона.
- Обычный `go test ./...` проверяет пакеты без Docker-демона. Реальные Docker-тесты запускаются явно через `MCP_DOCKER_INTEGRATION=1`. Проверка сторонним клиентом, конфиг других серверов и чат CLI идут отдельными этапами общего плана. [План MCP](2026-12-06-mcp-demo-wsl.md#обязательные-этапы-после-демо)

## Файлы

| Файлы | Что реализуют |
| --- | --- |
| `infra/mcp-demo/Dockerfile`, `infra/mcp-demo/Dockerfile.dockerignore` | Отдельная сборка исполняемого файла и минимальный контекст сборки. |
| `sandbox/stream.go`, `sandbox/stream_test.go`, `sandbox/stream_integration_test.go` | Живой stdin/stdout, разделение stderr, EOF, статус exec и отмена. |
| `sandbox/session.go`, `sandbox/session_test.go` | Идентификатор сессии, ошибка отсутствующего образа и сохранение ошибки очистки при сбое запуска. |
| `cmd/mcp-demo/main.go`, `cmd/mcp-demo/docker.go` | Флаг `--docker`, временная сессия, передача потоков существующему MCP-клиенту и вывод результата. |
| `cmd/mcp-demo/docker_integration_test.go` | Прогоны через настоящий Docker Engine, включая проверку исчезновения конкретного контейнера. |
| `docs/superpowers/plans/2026-12-06-mcp-demo-wsl.md` | Отметка завершения общего этапа Docker и ссылка на результаты приёмки. |

## Что проверить при ревью

- MCP-клиент закончил читать, а сервер выписал ещё одну строку перед выходом. Дочитывание завершается, stderr отделён, код выхода известен.
- Соединение не поддерживает полузакрытие или отменено при блокирующем чтении. Ошибка объясняет причину, подключение закрывается, рабочие горутины завершаются.
- Docker вернул ошибку после создания контейнера. Попытка удаления сохраняет собственную ошибку вместе с исходным сбоем запуска.
- Образ отсутствует. Команда сообщает тег и команду сборки, вывод кода пуст. Тест не меняет пользовательский образ.
- Зависание и отмена происходят после подтверждённого начала MCP-обмена. Docker API подтверждает `NotFound` для точного ID каждого завершённого контейнера.

---

## Задача 1. Сборка локального образа

**Файлы.** Создать `infra/mcp-demo/Dockerfile` и `infra/mcp-demo/Dockerfile.dockerignore`.

**Контракт.** Результат `docker build` — локальный тег `otsoos/mcp-demo:local` с исполняемым `/usr/local/bin/mcp-demo` для архитектуры образа.

- [x] В терминале WSL выполнить `unset DOCKER_CONTEXT` и `export DOCKER_HOST=unix:///var/run/docker.sock`, чтобы CLI и SDK работали с одним движком. Проверить `go env GOOS`, `go version`, `test -S /var/run/docker.sock` и `docker info --format '{{.OSType}}/{{.Architecture}}'`. Ожидаются Linux Go 1.26+, доступный сокет и Linux-движок.
- [x] Подготовить разрешающий список в `Dockerfile.dockerignore`. Включить `go.mod`, `go.sum`, `cmd/mcp-demo`, `internal/mcpdemo`, `sandbox` и `shell` с их родительскими каталогами. Контекст должен состоять из входов Go-сборки, в том числе после добавления импорта `sandbox` в CLI. [Правила контекста](https://docs.docker.com/build/concepts/context/#dockerignore-files)
- [x] Сделать многоэтапный Dockerfile с Go 1.26 на этапе сборки и `alpine:3.22` на финальном. Собрать `CGO_ENABLED=0 GOOS=linux GOTOOLCHAIN=local go build -buildvcs=false -trimpath -o /out/mcp-demo ./cmd/mcp-demo`. В финальный образ копировать бинарник по абсолютному пути с правом исполнения для пользователя песочницы. Команду внутри сессии задаёт CLI.
- [x] Выполнить сборку. Проверить, что команда `docker run --rm -i --network none --read-only --user 10001:10001 --entrypoint /usr/local/bin/mcp-demo otsoos/mcp-demo:local serve </dev/null` завершается с кодом 0 и пустым stdout. Это проверка образа и бинарника. Полный запуск через `sandbox.Session` проверяется позже.
- [x] Сделать коммит только с Dockerfile и файлом контекста.

## Задача 2. Потоковый запуск в песочнице

**Файлы.** Создать `sandbox/stream.go`, `sandbox/stream_test.go` и `sandbox/stream_integration_test.go`. Дополнить `sandbox/session.go` и создать `sandbox/session_test.go`.

**Интерфейсы.**

- `func (s *Session) ID() string` сообщает неизменяемый ID контейнера.
- `func (s *Session) RunStream(ctx context.Context, cmd Command, exchangeTimeout time.Duration, exchange func(stdout io.Reader, stdin io.Writer) error) (Result, error)` использует те же `Command` и `Result`, что `Execute`. Stdout передаётся в callback, а результат сообщает конечный `ExitCode`, ограниченный `Stderr` и `Truncated`. Callback владеет только чтением и записью во время вызова. Песочница владеет трубами и подключением к exec. Вызывающий код владеет контейнером.
- `sandbox.ErrImageNotFound` помечает 404, полученный именно на `ContainerCreate`. Изначальная ошибка Docker должна оставаться доступной по цепочке. Ошибка старта уже созданного контейнера включает результат попытки удаления при его сбое.

- [x] Добавить `TestCloseStreamInput` для соединения `net.Pipe` без поддержки `CloseWrite`. Ожидать диагностируемую ошибку. Добавить `TestOpenWithConfigFailures` с локальным `httptest.Server` и Moby-клиентом с `WithHost` и `WithAPIVersion("1.57")`. При `POST /containers/create` с 404 ожидать `errors.Is(err, ErrImageNotFound)`. При успешном create, 500 на start и 500 на delete ожидать оба сообщения в ошибке.
- [x] Добавить `TestRunStreamIntegration` с флагом `MCP_DOCKER_INTEGRATION=1` и отдельной сессией на каждый случай. Тест удаляет свою сессию через `t.Cleanup` с независимым ограниченным контекстом. Запустить в образе демо тестовую команду `sh -c`, которая печатает `ready` в stdout, читает строку из stdin, повторяет её в stdout, печатает диагностическую строку в stderr, ждёт EOF на stdin, печатает поздний stdout и выходит с кодом 7. Callback должен прочитать `ready` до выхода процесса, отправить аргумент, проверить ответ и вернуться до EOF. Проверить выход 7, дочитывание позднего stdout и отделённый stderr, включая усечение по `OutputBytes`. Второй случай блокирует чтение callback, отменяет контекст после `ready` и проверяет `errors.Is(err, context.Canceled)` и возврат в пределах тестового дедлайна.
- [x] Запустить `MCP_DOCKER_INTEGRATION=1 go test ./sandbox -run 'Test(CloseStreamInput|OpenWithConfigFailures|RunStreamIntegration)' -count=1`. Ожидать отказ сборки из-за отсутствующих API.
- [x] Добавить `Session.ID`, классификацию отсутствующего образа и `errors.Join` для ошибки запуска и ошибки отката. При откате использовать отдельный ограниченный контекст. Использовать существующий `Session.Close` для удаления по известному ID.
- [x] Реализовать `RunStream`. Проверить команду и отмену до `ExecCreate`, сериализовать с другими вызовами сессии через `s.mu`. Ограничить `ExecCreate` и `ExecAttach` одним контекстом подготовки на основе `Config.TimeoutSeconds`. Установить `AttachStdin/Stdout/Stderr=true` и `TTY=false`. `ExecAttach` запускает процесс, отдельный `ExecStart` не нужен. [Moby ExecAttach](https://github.com/moby/moby/blob/client/v0.6.3/client/container_exec.go#L93-L133)
- [x] Запустить демультиплексор `stdcopy.StdCopy` с `attach.Reader`. Stdout направить в `io.Pipe`, stderr — в существующий `limitedBuffer`. Завершение демультиплексора закрывает пишущий конец трубы и передаёт ошибку читателю. Считывать результат буфера stderr после завершения этой горутины. Передать `attach.Conn` callback как stdin и запустить таймер обмена после attach.
- [x] При возврате callback остановить отсчёт обмена. Затем начать дочитывать stdout в `io.Discard` с единственным читателем, проверить `attach.Conn.(client.CloseWriter)` в `closeStreamInput(conn net.Conn) error` и вызвать `CloseWrite`. Дождаться EOF и проверить `ExecInspect`. Если процесс ещё выходит, повторять проверку с интервалом 25 мс до конца общего двухсекундного бюджета завершения. Использовать статус, когда `Running == false`. [Полузакрытие в Moby](https://github.com/moby/moby/blob/client/v0.6.3/client/hijack.go#L173-L185) · [Испекция exec](https://github.com/moby/moby/blob/client/v0.6.3/client/container_exec.go#L145-L185)
- [x] При отмене, ошибке половинного закрытия или дедлайне закрыть attach и обе стороны трубы, дождаться выхода callback и рабочих горутин. Сохранить `context.Canceled` или `context.DeadlineExceeded` вместо вторичной ошибки закрытой трубы. Сохранить ошибку callback вместе с ошибкой завершения, если обе есть. При выходе вернуть управление владельцу сессии для удаления контейнера.
- [x] Повторить целевой запуск тестов и проверить `ok`. Сделать коммит файлов песочницы и её тестов.

## Задача 3. Docker-режим команды и проверки очистки

**Файлы.** Дополнить `cmd/mcp-demo/main.go`. Создать `cmd/mcp-demo/docker.go` и `cmd/mcp-demo/docker_integration_test.go`.

**Интерфейс.** `func runDockerDemo(ctx context.Context, cfg sandbox.Config, command sandbox.Command, length int, trace bool, stdout, stderr io.Writer) error` использует `sandbox.Create`, `Session.ID` и `Session.RunStream`. Параметры образа и команды позволяют подставить фикстуры внутри Go-тестов. Публичная CLI-команда использует фиксированные тег и путь из спеки.

- [x] Добавить интеграционный `TestRunDockerDemoIntegration` с подслучаями `success`, `tool_error`, `missing_image`, `attach_failure`, `cancel` и `timeout`. Для успеха и ошибки инструмента запускать сервер из образа и проверять кадры, статус, stdout и отдельную stderr-диагностику. Отдельный stderr-маркер можно напечатать перед `exec /usr/local/bin/mcp-demo serve` только в фикстуре.
- [x] Для `missing_image` передать уникальный тег, отсутствие которого предварительно подтверждено `ImageInspect` с `errdefs.IsNotFound`. Проверить тег и команду сборки в ошибке, пустой stdout и отсутствие ID запуска. Для `attach_failure` указать несуществующий путь команды внутри готового образа и проверить ошибку и удаление созданного контейнера.
- [x] Для отмены и тайм-аута тестовая команда считывает `initialize`, отправляет ответ с ID 1, версией `2025-11-25`, `capabilities.tools: {}` и `serverInfo` с именем и версией, затем выполняет `exec sleep 300`. Тестовый writer через канал наблюдает «Согласовали MCP» в stderr клиента. Отменять `ctx` после этого сигнала. Для тайм-аута дождаться пятисекундного дедлайна и также убедиться, что сигнал был. Ожидать соответствующий `errors.Is` и пустой stdout.
- [x] В тестах сохранить полный ID из строки `Контейнер MCP <ID>`. Пока зависшая фикстура работает, проверить через `ContainerInspect` образ, пользователя `10001:10001`, `ReadonlyRootfs`, `NetworkMode == "none"`, tmpfs и отсутствие bind mounts. После успеха, ошибки инструмента, сбоя запуска команды, отмены и тайм-аута проверить `errdefs.IsNotFound` по точному ID через отдельный Docker-клиент. Предусмотреть аварийный `t.Cleanup` только для этого ID после фиксации результата проверки. [ContainerInspect в Moby](https://github.com/moby/moby/blob/client/v0.6.3/client/container_inspect.go)
- [x] Запустить `MCP_DOCKER_INTEGRATION=1 go test ./cmd/mcp-demo -run '^TestRunDockerDemoIntegration$' -count=1`. Ожидать отказ сборки из-за отсутствующей `runDockerDemo`.
- [x] Добавить флаг `--docker`. После разбора флагов использовать общий сигнальный контекст. Для Docker передать `sandbox.DefaultConfig()` с `Image = "otsoos/mcp-demo:local"` и `TimeoutSeconds = 15`, а также `sandbox.Command{Args: []string{"/usr/local/bin/mcp-demo", "serve"}}`. Прямой запуск продолжает идти через штатный `runDemo`.
- [x] Реализовать `runDockerDemo`. Ограничить `Create` пятнадцатью секундами. При `ErrImageNotFound` добавить тег и инструкцию сборки. После создания напечатать ID в stderr и вызвать `RunStream` с пределом обмена 5 с. В callback передать его потоки в `mcpdemo.RunClient` и сохранить возвращённый код. Читать результат callback только после возврата `RunStream`.
- [x] После `RunStream` удалить контейнер через `Session.Close` с `context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)`. Объединить ошибку обмена, ненулевой статус exec и ошибку очистки при наличии. Перенести ограниченный stderr в диагностику. Печатать код только когда обмен и удаление успешны и контекст не отменён. Проверку отсутствия контейнера в успешном интеграционном тесте выполнить уже на первой записи в stdout.
- [x] Пересобрать образ по команде из задачи 1. Запустить `go test ./sandbox ./cmd/mcp-demo -count=1` и `MCP_DOCKER_INTEGRATION=1 go test ./sandbox ./cmd/mcp-demo -count=1`. Ожидать `ok` для обоих пакетов в обоих прогонах. Сделать коммит файлов CLI и его тестов.

## Задача 4. Финальная приёмка в WSL

- [x] С подготовленным образом запустить `go test ./... -count=1` и `MCP_DOCKER_INTEGRATION=1 go test -race ./sandbox ./cmd/mcp-demo -count=1`. Проверить итог обоих прогонов, а также результаты подслучаев отмены, тайм-аута и `NotFound` в интеграционных тестах.
- [x] Выполнить четыре вызова из корня и сверить stdout, stderr и статус по таблице.

| Команда | Что подтвердить |
| --- | --- |
| `go run ./cmd/mcp-demo` | Шесть цифр, статус 0, шаги прямого запуска в stderr. |
| `go run ./cmd/mcp-demo --docker` | Шесть цифр, статус 0, ID контейнера в stderr. |
| `go run ./cmd/mcp-demo --docker --length 8 --trace` | Инициализация, список и вызов по MCP `2025-11-25`. В запросе `length: 8`. В stdout восемь цифр, равных тексту из ответа на тот же RPC ID. |
| `go run ./cmd/mcp-demo --docker --length 0 --trace` | Аргумент `0` дошёл до сервера, ответ содержит `isError: true`, stdout пуст, статус ненулевой. |

- [x] Проверить по сохранённым ID события запуска и удаления из Docker или использовать уже проверенные интеграционными тестами условия `ContainerInspect`. Сверить трассу по разобранным JSON-строкам и направлениям.
- [x] В отчёте сохранить команды и результаты тестов, включая подтверждение удаления контейнеров и условия WSL. Отметить Docker-этап в общем плане после этой приёмки. [Дальнейшие этапы](2026-12-06-mcp-demo-wsl.md#обязательные-этапы-после-демо)

## Результат приёмки

В WSL с Go 1.26.5 и Docker Engine Linux x86_64 образ собран через официальный сборочный образ Go 1.26 на Alpine. Прошли полный прогон Go-тестов и целевые Docker-тесты песочницы и команды с детектором гонок. Четыре CLI-прогона подтвердили прямой запуск, получение кода в Docker, совпадение восьмизначного кода с ответом MCP и отказ сервера при длине 0. Для каждого Docker-прогона точный ID контейнера вернул HTTP 404 после завершения.

Тесты также подтверждают удаление контейнера при отмене, внутреннем тайм-ауте, сбое подключения к exec и закрытии stderr. В сценарии отсутствующего образа используется отдельный тестовый тег.
