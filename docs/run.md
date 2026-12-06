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
### Чаты и общая память

```powershell
go run ./cmd/agent-shell --remember report-format "Отчёты сдаём в XLSX"
go run ./cmd/agent-shell --facts
go run ./cmd/agent-shell --chat planning "Какой формат нужен для отчёта?"
go run ./cmd/agent-shell --remember report-format "Теперь отчёты сдаём в PDF"
go run ./cmd/agent-shell --forget report-format
```

`--chat` и `--session` открывают одну и ту же именованную историю. Общие факты хранятся отдельно в пользовательском каталоге конфигурации, файл `otsoos/agent-shell/facts.json`. Управление фактами работает офлайн. Только явная команда записи меняет текст факта. При отправке сообщения CLI передаёт выбранные факты в Groq вместе с текущим запросом. При ограниченном бюджете первыми попадают совпадения локального векторного поиска TF-IDF. Удаление факта прекращает его подстановку; старые сообщения в истории чатов сохраняются.
Для именованного чата CLI монтирует отдельную папку пользовательского каталога конфигурации в `/workspace`. Файлы сохраняются между запусками; контейнер и его процессы завершаются после запроса. Для таких файлов действует доступное место на диске. Без имени чата `/workspace` временный.
В именованном чате модель может вызвать `search_chat_history`, чтобы сверить точную деталь с исходной перепиской после сжатия. Поиск по словам и фразам возвращает до трёх дословных фрагментов с номерами сообщений и ролями из текущего чата.
