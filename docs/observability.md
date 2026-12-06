# Наблюдаемость

Команды ниже выполняются из корня репозитория в PowerShell 7.

## Что показывает наблюдаемость

- **JSON-логи Go** показывают результат и длительность хода и его операций.
- **Jaeger** показывает путь хода через очередь, воркер, модель и инструменты. В сервисном режиме ищи цепочку `job.accept → job.run → model.call → litellm.request`.
- **PostgreSQL LiteLLM** хранит записи запросов и расчётного расхода. Grafana показывает сводку и детализацию по этим записям.

| Поле | Что связывает |
| --- | --- |
| `task_id` | Ходы одного диалога из Telegram и CLI |
| `job_id` | Один ход, его трассу и записи расхода |
| `trace_id` | JSON-события Go и спаны Jaeger |
| `model_call_id` | Один запрос Go к LiteLLM и его запись учёта |

## Локальная диагностика агента

Чтобы записать структурированные события одного хода, включи режим диагностики перед запуском агента.

```powershell
$env:OTSOOS_OBSERVABILITY_LOGS = '1'
go run ./cmd/gateway-check
```

Тот же режим работает с `go run ./cmd/agent-shell`. События в JSON идут в stderr, текст ответа — в stdout. `model_call_id` связывает событие модельного запроса с метаданными LiteLLM. Поля `usage_status` и токены показывают данные, полученные из ответа LiteLLM. Для учёта происхождения токенов нужна проверка ответа провайдера до нормализации шлюзом.

Для отправки трасс в запущенный OTLP HTTP-приёмник задай `OTEL_EXPORTER_OTLP_ENDPOINT`. Например, для локального приёмника на порту 4318 укажи `http://127.0.0.1:4318`. В JSON-событиях появятся `trace_id` и `span_id`.

### Collector и Jaeger

При запуске с оверлеем шлюз и Go-агент отправляют трассы в один Collector. Collector очищает атрибуты, события и описания статусов перед экспортом в Jaeger. Интерфейс Jaeger доступен по [локальному адресу](http://127.0.0.1:16686). Jaeger хранит до 2000 трасс в памяти.

```powershell
docker compose -f compose.yaml -f compose.observability.yaml up -d
$env:OTEL_EXPORTER_OTLP_ENDPOINT = 'http://127.0.0.1:4318'
go run ./cmd/gateway-check
```

Оверлей включает подтверждение токенов для Groq через закреплённый адаптер LiteLLM. Обработчик читает два целых счётчика в ответе провайдера до нормализации LiteLLM. Для потока он учитывает данные при получении `[DONE]`. Точный ключ состоит из идентификатора вызова LiteLLM и идентификатора ответа провайдера. Отчёт связывает их со строкой расхода, когда она появляется в PostgreSQL.

Нулевые счётчики из полного ответа считаются подтверждёнными. Пропущенный `usage`, неполные или ошибочные счётчики и незавершённый поток не добавляют подтверждённых токенов. Подтверждение хранит только идентификаторы, статус и счётчики. При недоступной записи шлюз продолжает выдавать ответы.

## Проверка живого диалога Telegram → CLI

1. Подготовь `.env` по [README](../README.md). Нужны ключ Groq, токен бота и разрешённый Telegram ID.
2. Подними шлюз с оверлеем, выставь `OTEL_EXPORTER_OTLP_ENDPOINT` и запусти `go run ./cmd/telegram` в том же окне. Команда запускает бота и сервис задач.
3. В личном чате отправь `/new`, попроси бота запомнить тестовый код и дождись ответа. Перезапусти сервис с тем же окружением.
4. В другом окне выполни `go run ./cmd/agent-shell -backend=service`. Через `/resume` выбери диалог и попроси повторить код.
5. Найди две записи `job.accept` в JSON-логах бота. Проверь один `task_id` и две пары `job_id` и `trace_id`. Открой обе трассы в Jaeger и найди соответствующие записи LiteLLM.

Для сверки живого расхода открой PostgreSQL того же Compose-проекта.

```powershell
docker compose -f compose.yaml -f compose.observability.yaml exec database psql -U litellm -d litellm
```

В SQL подставь идентификатор из `job.accept` и повтори запрос для второго хода.

```sql
SELECT s.metadata #>> '{spend_logs_metadata,trace_id}' AS trace_id,
       s.model_group, o.usage_status, o.input_tokens, o.output_tokens, s.spend
FROM public."LiteLLM_SpendLogs" AS s
LEFT JOIN observability.provider_usage_observation AS o
  ON o.gateway_call_id = COALESCE(NULLIF(s.litellm_call_id, ''), s.metadata->>'litellm_call_id')
 AND o.response_id = s.request_id
WHERE s.metadata #>> '{spend_logs_metadata,job_id}' = 'JOB_ID';
```

`provider_reported` означает, что Groq вернул счётчики в исходном ответе. Для бесплатного маршрута `spend = 0` допустим при подтверждённых токенах. Если строки ещё нет, подожди несколько секунд до записи пакета LiteLLM. [Результаты живого прогона](superpowers/plans/2026-12-06-observability.md)

## Изолированная проверка трассы и расхода

Для проверки используй отдельный Docker-проект `otsoos-observability`. В нём LiteLLM вызывает синтетический backend. Скрипт печатает ссылку на трассу и проверяет два вызова модели, промежуточный инструмент и два дочерних запроса LiteLLM. Сервисы остаются запущены для просмотра.

```powershell
$probe = @('--project-name', 'otsoos-observability',
    '-f', 'infra/observability/probe/compose.yaml',
    '-f', 'infra/observability/probe/compose.tracing.yaml',
    '-f', 'infra/observability/probe/compose.spend.yaml')
docker compose @probe pull
./scripts/observability-trace.ps1
docker compose @probe up -d --pull never grafana
```

Проверка токенов использует тот же Groq-адаптер с локальным синтетическим backend. Она создаёт временный ключ в тестовом шлюзе, сверяет ответы и отчёт и оставляет контейнеры запущенными.

```powershell
python -B ./infra/observability/probe/verify_provider_usage.py --gateway http://127.0.0.1:14000 --db-container otsoos-observability-database-1
```

Дашборд «Расход LiteLLM» читает отчётное представление PostgreSQL. В нём есть фильтры по времени, маршруту, `job_id` и `trace_id`, сводка и детализация. Условная стоимость синтетических маршрутов выведена отдельно. Токены LiteLLM без подтверждения ответа провайдера показаны как неподтверждённые. Тестовая БД и трассы существуют до остановки контейнеров. По завершении просмотров останови этот проект командой `docker compose @probe down`. [Дашборд](http://127.0.0.1:3000/d/litellm-spend-overview/rashod-litellm)
