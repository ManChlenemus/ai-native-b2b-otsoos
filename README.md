# otsoos

Go-агент с LiteLLM, файловыми инструментами, песочницей Docker и двумя каналами: CLI и Telegram. В общем режиме сервис хранит диалоги и обрабатывает сообщения по очереди. Каждый разрешённый Telegram ID имеет свою историю; тот же диалог можно открыть из CLI, выбрав этот ID.

## Подготовка на Windows

Нужны Go версии из `go.mod`, PowerShell и запущенный Docker Desktop с Linux-контейнерами. Все команды ниже выполняются из корня репозитория.

Если `.env` ещё нет, создай его: `./scripts/gateway-init.ps1`. Скрипт не перезаписывает существующий файл. Затем открой `notepad .env` и один раз скачай образ песочницы: `docker pull alpine:3.22`.

В `.env` укажи `GROQ_API_KEY`. Для Telegram добавь `TELEGRAM_BOT_TOKEN` и `TELEGRAM_ALLOWED_USER_IDS` — числовые ID через запятую, как в `.env.example`. `OTSOOS_SERVICE_TOKEN`, `OTSOOS_SERVICE_URL` и переменные `LLM_GATEWAY_*` для обычного локального запуска вручную задавать не требуется. `.env` не добавляй в Git.

## Один CLI

```powershell
./start.ps1
```

Скрипт поднимет LiteLLM и откроет интерактивный чат `main`. Для отдельного чата: `./start.ps1 -Chat work`. Команда `/help` показывает возможности, `/exit` завершает CLI. Этот режим хранит собственные именованные чаты и файлы, без общей очереди Telegram.

## Общий диалог CLI и Telegram

Сначала останови ранее запущенный экземпляр этого Telegram-бота. Один и тот же токен бота нельзя одновременно использовать в двух процессах с `getUpdates`.

В первом окне PowerShell:

```powershell
docker compose up -d
go run ./cmd/telegram
```

Команда запускает и Telegram-бота, и локальный HTTP-сервис с общей очередью. Оставь её работающей. Адрес и локальный сервисный ключ Go-программы сохраняют сами.

Во втором окне PowerShell, из того же каталога и под той же учётной записью Windows:

```powershell
go run ./cmd/agent-shell -backend=service
```

По умолчанию CLI использует первый ID из `TELEGRAM_ALLOWED_USER_IDS`. Для другого участника:

```powershell
go run ./cmd/agent-shell -backend=service -telegram-user=123456789
```

Чтобы проверить общую историю, напиши сообщение в CLI, затем отправь боту `/resume` и продолжи диалог. Или начни в Telegram, а в CLI введи `/resume`, выбери диалог и отправь уточнение. `/new` начинает новый диалог. В Telegram также доступны `/tasks` и `/task ID`. В CLI — `/help` и `/exit`. Сообщения разных ID изолированы друг от друга.

Для остановки нажми Ctrl+C в окне бота. Когда шлюз больше не нужен, выполни `docker compose stop`. История и файлы рабочих областей остаются на диске пользователя после остановки.

## Проверки и документация

```powershell
go test ./...
go vet ./...
```

Устройство проекта описано в [архитектуре](docs/architecture.md), контракт сервиса — в [API задач](docs/task-service-api.md), распределение работы — в [ответственности](docs/responsibility.md).

[Запуск наблюдаемости, Jaeger и дашборда расхода](docs/observability.md).
