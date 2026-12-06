# Запуск агента otsoos

Команды выполняются из корня проекта в PowerShell 7. Понадобятся Go (версия указана в `go.mod`) и запущенный Docker Desktop в режиме Linux-контейнеров.

## Первый запуск

Если `.env` уже настроен, переходи к запуску шлюза. На новой машине создай локальные ключи:

```powershell
./scripts/gateway-init.ps1
notepad .env
```

Добавь в конец файла две строки. Вместо `вставь_ключ_Groq` укажи свой ключ. Текущий маршрут `assistant` использует Groq. Переменную OpenRouter также требует текущий Compose, поэтому для этого маршрута достаточно непустой заглушки.

```dotenv
GROQ_API_KEY=вставь_ключ_Groq
OPENROUTER_API_KEY=unused
```

Один раз скачай образ песочницы:

```powershell
docker pull alpine:3.22
```

## Запуск шлюза и агента

```powershell
docker compose up -d
$env:LLM_GATEWAY_KEY = (Get-Content .env -match '^LITELLM_MASTER_KEY=') -replace '^LITELLM_MASTER_KEY='
Invoke-RestMethod http://127.0.0.1:4000/health/readiness
```

Если шлюз ещё запускается, повтори последнюю команду через несколько секунд. Когда появится `healthy`, выполни в этом же окне:

```powershell
go run ./cmd/agent-shell -single-round "Выполни hostname и верни только имя хоста"
```

Строка `model -> shell` показывает команду модели, а `tool -> model` — результат из контейнера. Сравни имя в `stdout` с финальным ответом. Флаг `-single-round` ограничивает модель одним раундом вызовов инструментов.

## Проверка запуска песочницы по необходимости

Открой второе окно PowerShell и оставь в нём наблюдение:

```powershell
docker events --filter type=container --filter image=alpine:3.22 --format '{{.Action}} {{.Actor.ID}}'
```

В первом окне выполни команды по очереди:

```powershell
go run ./cmd/agent-shell "Привет, как дела?"
go run ./cmd/agent-shell -single-round "Выполни hostname и верни только имя хоста"
```

Если на приветствие модель ответила напрямую, во втором окне событий не будет. При вызове `shell` появятся `create`, `start`, события исполнения и `destroy` для одного контейнера. Наблюдение завершается по Ctrl+C.

## Профиль PowerShell 7

```powershell
docker pull mcr.microsoft.com/powershell:7.4-ubuntu-22.04
go run ./cmd/agent-shell -profile powershell -single-round 'Выполни $PSVersionTable.PSVersion.ToString() и верни версию'
```

## Остановка шлюза

```powershell
docker compose stop
```