# Запуск агента otsoos

Команды выполняются из корня проекта. Понадобится Go (версия указана в `go.mod`). Для запуска шлюза и песочницы используй PowerShell 7 и запущенный Docker Desktop в режиме Linux-контейнеров.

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

## Демо Яндекс Календаря в CLI

[Краткая инструкция по подключению и использованию календаря](calendar.md).

1. Открой `calendar.yandex.ru`. В списке слева наведи курсор на нужный календарь и выбери **Открыть настройки**. На вкладке **Экспорт** скопируй ссылку **iCal**. CLI будет читать события выбранного календаря по этой подписке. [Экспорт событий в Яндекс Календаре](https://yandex.ru/support/yandex-360/customers/calendar/web/ru/data-exchange/export)
2. Выполни команды в PowerShell. Когда появится запрос, вставь ссылку и нажми Enter. Введённая ссылка не отображается и не попадает в историю команд.

```powershell
$calendarDir = Join-Path $env:LOCALAPPDATA 'otsoos\yandex-calendar'
New-Item -ItemType Directory -Force -Path $calendarDir | Out-Null
$icalUrl = Read-Host 'Ссылка iCal из Яндекс Календаря' -AsSecureString
try {
    $calendarFile = Join-Path $calendarDir 'ical.url'
    [IO.File]::WriteAllText($calendarFile, [System.Net.NetworkCredential]::new('', $icalUrl).Password.Trim())
} finally {
    $icalUrl.Dispose()
}
```

Храни ссылку как пароль. Она даёт доступ к выгрузке событий календаря. Файл `%LOCALAPPDATA%\otsoos\yandex-calendar\ical.url` хранит ссылку открытым текстом за пределами репозитория и наследует права доступа от папки профиля Windows. CLI использует ссылку для запросов к Яндексу. Названия и время найденных событий передаются модели через LiteLLM и остаются в истории текущего чата.

### Запуск CLI с календарём

Запусти [локальный шлюз](#запуск-шлюза-и-агента). В PowerShell из корня проекта загрузи ключ из `.env` в переменную окружения и запусти CLI.

```powershell
$keyLine = Get-Content -LiteralPath .env | Where-Object { $_.StartsWith('LITELLM_MASTER_KEY=') } | Select-Object -First 1
if (!$keyLine) { throw 'В .env отсутствует LITELLM_MASTER_KEY' }
$env:LLM_GATEWAY_KEY = $keyLine.Substring('LITELLM_MASTER_KEY='.Length)
go run ./cmd/assistant -backend=agent
```

Для проверки выбери существующее событие в этом календаре или создай демонстрационное. Спроси «Какие у меня события сегодня?» для события на сегодня или укажи его дату. Сверь название и время в ответе с календарём. CLI читает iCal при каждом обращении к календарю. Границы дня определяются в `Europe/Moscow` по умолчанию. Чтобы выбрать другой часовой пояс, задай `OTSOOS_CALENDAR_TIME_ZONE` перед запуском CLI.

## Google Calendar в CLI

CLI выбирает Google Calendar, когда файл `yandex-calendar\ical.url` отсутствует, а Google Calendar настроен.

1. Войди в Google Cloud под тем же аккаунтом, календарь которого покажешь на демо. Создай проект в режиме **Personal** и OAuth-клиент типа **Desktop app**. Скачай JSON в окне создания клиента. [Настройка Google Auth Platform](https://support.google.com/cloud/answer/15544987)
2. Включи **Google Calendar API** в этом проекте. CLI запрашивает область `https://www.googleapis.com/auth/calendar.events.owned.readonly` и читает события основного календаря аккаунта. [Области доступа Calendar API](https://developers.google.com/workspace/calendar/api/auth)
3. Перемести скачанный JSON в `%LOCALAPPDATA%\otsoos\google-calendar\credentials.json`. Создай папку `google-calendar`, если её ещё нет. Выполни команды из раздела [Запуск CLI с календарём](#запуск-cli-с-календарём).

При первом запуске с `credentials.json` CLI откроет браузер. Разреши чтение календаря под аккаунтом демо. После подтверждения браузер вернёт результат CLI через локальный адрес `127.0.0.1`.

CLI хранит токен обновления в обычном JSON-файле `%LOCALAPPDATA%\otsoos\google-calendar\token.json` без дополнительного шифрования. Это папка профиля Windows за пределами репозитория Git. Доступ к файлу определяется правами Windows на папку профиля. CLI повторно использует токен между запусками. Если отозвать доступ в Google, при следующем запуске понадобится снова подтвердить его в браузере. OAuth-токен используется в запросах к Google. CLI передаёт названия и время найденных событий модели через LiteLLM и сохраняет их в истории текущего чата, поэтому они могут попасть в последующие запросы этого чата.

Для проверки создай в основном календаре встречу на сегодня и спроси «Какие у меня встречи сегодня?». Перенеси встречу на другое время в Google Calendar и задай тот же вопрос снова. Ответ должен показать новое время. CLI запрашивает актуальные события при каждом обращении к календарю. Границы дня определяются в `Europe/Moscow` по умолчанию. Чтобы выбрать другой часовой пояс, задай `OTSOOS_CALENDAR_TIME_ZONE` перед запуском CLI.

## Запуск CLI с сервисом задач

Для подключения нужен запущенный сервис задач и выданный для него токен. По умолчанию CLI подключается к `http://127.0.0.1:8080`. Для сервиса на другой машине задай его HTTPS-адрес в `OTSOOS_SERVICE_URL`. [Контракт сервиса задач](task-service-api.md#подключение-и-владелец)

В PowerShell 7 выполни команды, подставив токен сервиса задач.

```powershell
$env:OTSOOS_SERVICE_TOKEN = 'токен_сервиса_задач'
go run ./cmd/assistant -backend=service
```

В Bash под WSL выполни те же шаги.

```bash
export OTSOOS_SERVICE_TOKEN='токен_сервиса_задач'
go run ./cmd/assistant -backend=service
```

Введи вопрос. По умолчанию CLI открывает поток SSE и выводит ответ фрагментами по мере поступления. Чтобы опрашивать статус по `job_id` и вывести ответ целиком после завершения, запусти CLI с `-service-output=poll`.

Чтобы вернуться к сохранённому диалогу, введи `/resume` и выбери его номер. CLI покажет историю. В режиме SSE для активного хода CLI откроет поток, выведет накопленный текст из снимка (`snapshot`) и продолжит выводить новые фрагменты. Если поток оборвался до завершения, снова открой диалог через `/resume`. Готовый ответ появится в истории, а для активного хода CLI откроет новый поток со снимком. Для выхода введи `/exit`.

В WSL можно посмотреть события SSE напрямую. Подставь `job_id` нужного хода.

```bash
job_id='<id>'
curl -N "${OTSOOS_SERVICE_URL:-http://127.0.0.1:8080}/v1/jobs/${job_id}/events" \
  -H "Authorization: Bearer $OTSOOS_SERVICE_TOKEN" \
  -H 'Accept: text/event-stream'
```
