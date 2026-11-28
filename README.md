# sis2-protocol

Сравнение gRPC (HTTP/2 + Protobuf) и REST (HTTP/1.1 + JSON) для сервиса коротких ссылок в рамках SIS #2.
Цель проекта — измерить разницу в latency (p50/p95/p99) и размере payload, а также продемонстрировать реализацию идемпотентности, таймаутов и ретраев.

Для целевой публичной архитектуры SIS #1 выбран REST: редирект браузера использует стандартный HTTP `Location`. gRPC-сервер в проекте сохранён для сравнительного эксперимента SIS #2.

## 🏗 Архитектура

Полный дизайн SIS #1 (FR/NFR, REST-контракт, оценки ёмкости, кэширование,
масштабирование и отказоустойчивость): [docs/system-design.md](docs/system-design.md).

Проект состоит из двух независимых серверов (REST и gRPC), которые используют общую бизнес-логику (`internal/domain`).

```mermaid
graph TD
    Client[Client / Benchmark] -->|HTTP POST| RestServer[REST Server :8080]
    Client -->|gRPC| GrpcServer[gRPC Server :9090]

    RestServer -->|JSON| Domain[Domain Logic]
    GrpcServer -->|Protobuf| Domain

    Domain -->|Idempotency Check| Store[(In-Memory / PostgreSQL Store)]

    style Client fill:#f9f,stroke:#333,stroke-width:2px
    style RestServer fill:#bbf,stroke:#333,stroke-width:1px
    style GrpcServer fill:#bbf,stroke:#333,stroke-width:1px
    style Domain fill:#bfb,stroke:#333,stroke-width:1px
    style Store fill:#fbb,stroke:#333,stroke-width:1px
```

## SIS #3 — Database tuning

Цель: подобрать схему и индексы для сервиса коротких ссылок, проверить планы
запросов через `EXPLAIN ANALYZE`, оценить партиционирование, read replica и
connection pooling, затем сравнить задержки до и после настройки.

Подробное описание схемы, планов и объяснение каждого улучшения:
[docs/database-tuning.md](docs/database-tuning.md).

### Нагрузка и данные

| Параметр | Цель |
|---|---:|
| Чтения | 5,000 RPS |
| Записи | 100 RPS |
| Read/write ratio | 50:1 |
| Целевая задержка | p99 < 50 ms |
| Целевой объём | 100 млн ссылок |

Seed загружает 100,000 URL-строк. Это тестовый размер, а не проверка работы
на 100 млн записей и не доказательство пропускной способности 5,000 RPS.

### Что настроено

- `urls` разбита на range-партиции по `created_at`; созданы партиции 2026,
  2027 и default.
- Есть первичный ключ `(id, created_at)`, составной unique-индекс
  `(short_code, created_at)`, индексы для `created_at` и URL digest, а также
  первичный ключ `idempotency_keys(idempotency_key)`.
- Docker Compose поднимает PostgreSQL primary, streaming replica и PgBouncer.
  PgBouncer работает в transaction mode: до 1,000 клиентских соединений,
  пул по умолчанию 50 серверных соединений и ещё до 10 резервных.
- `DATABASE_URL` используется для записи, `DATABASE_READER_URL` — для чтения
  через приложение.

### Результаты до/после

Измерения PostgreSQL 16 в Docker на Apple M1 Pro из локального отчёта:

| Сценарий | p50 | p95 | p99 |
|---|---:|---:|---:|
| До настройки | 8.563 ms | 12.098 ms | 14.331 ms |
| После настройки | 224 µs | 308 µs | 375 µs |

Улучшение p99 — примерно **38.2×**. Для временного запроса `EXPLAIN ANALYZE`
показал изменение с 3.267 ms и 385 buffer hits до 0.024 ms и 2 buffer hits
после добавления индекса по `created_at` (примерно **136×** для этого запроса).

PgBouncer в тихом локальном тесте дал p50 295 µs, p95 384 µs и p99 490 µs —
это медленнее прямого подключения в том же отчёте. Его цель здесь —
ограничивать и переиспользовать серверные соединения при конкурентной
нагрузке, а не ускорять одиночный запрос.

### Как проверить локально

```sh
make db-up
make db-seed
DATABASE_URL=postgres://app:app@localhost:5432/urls \
  go run ./db/cmd/latency 2000
make db-bench
```

`db/cmd/latency` делает 100 прогревочных запросов и затем измеряет указанное
число lookup-запросов. `make db-bench` показывает планы до/после для временной
выборки; это не автоматический повтор всех цифр из таблицы.

### Границы и известные ограничения

- Это локальный query-latency benchmark, не нагрузочный тест на 5,000 RPS и не
  тест на 100 млн записей. Результаты зависят от оборудования и состояния БД.
- PgBouncer не показал выигрыша в latency при низкой конкуренции; эффект
  пула нужно измерять при высокой параллельности.
- Уникальность `(short_code, created_at)` в partitioned table не гарантирует
  уникальность `short_code` между разными партициями. Для строгого инварианта
  нужен глобальный реестр коротких кодов.
- SQL в `db/run-benchmark.sh` и `db/benchmark.sql` использует даты/коды,
  которых нет в seed: seed создаёт даты в январе–феврале 2026 и коды с
  восьмизначным числом, тогда как запросы используют ноябрьские даты и
  другие коды. Перед защитой нужно выровнять тестовые данные и запросы, затем
  повторно снять `EXPLAIN ANALYZE`; текущие планы могут не отражать поиск
  реально существующих строк.
- Локальная streaming replica не означает автоматический failover.
- `db/cmd/latency` измеряет lookup через `idempotency_keys` и `urls`, а
  `make db-bench` отдельно исследует временные запросы. Не следует представлять
  эти результаты как end-to-end benchmark HTTP-редиректа.

