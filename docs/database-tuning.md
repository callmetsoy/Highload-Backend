# Database tuning benchmark

## Workload

The functional requirements covered by this assignment are:

- create short URLs
- redirect a short code to the original URL
- accept custom aliases
- expire links
- count redirects
- expose per-link statistics

The workload assumptions represented in the diagram are:

| Requirement | Target |
|---|---:|
| Read traffic | 5,000 RPS |
| Write traffic | 100 RPS |
| Read/write ratio | 50:1 |
| Tail latency | p99 below 50 ms |
| Stored links | 100 million |
| Availability | 99.99% |
| Short-code invariant | one short code maps to one original URL |

The benchmark models short-URL reads: resolve an idempotency key through the
global short-code registry, join it to the partitioned URL table, and return the
short code and destination URL. The database contains 100,000 URL rows. Each
measurement used 2,000 post-warmup calls.

## Schema

`urls` is partitioned by `created_at` into:

- `urls_2026`
- `urls_2027`
- `urls_default`

The indexes are:

- `(created_at DESC)` for recent-URL and retention queries
- `(short_code, created_at)` as the partitioned-table uniqueness constraint
- `(long_url)` digest lookup for duplicate-URL analysis
- a global primary key on `idempotency_keys(idempotency_key)`
- a global primary key on `short_code_registry(short_code)` for URL resolution

The URL rows contain `expires_at` for link expiry. Click counts are stored in
`url_stats`; `click_count` in `urls` is a legacy, unused column. The click worker
deduplicates events in `click_events` and updates the aggregate transactionally.
At the 100-million-link scale, partition retention, hot-partition placement,
and asynchronous click aggregation should prevent analytics writes from
competing with redirect reads.

Idempotency keys are stored separately because PostgreSQL partitioned-table unique
constraints must include the partition key. The short-code registry separately
enforces global code uniqueness across URL partitions and supplies the `created_at`
partition key for a direct URL lookup. Both the registry and URL row are written
in the same transaction.

## Deployment

`docker-compose.yml` starts:

- PostgreSQL primary on port 5432
- streaming PostgreSQL replica on port 5433
- PgBouncer in transaction mode on port 6432

Writes use `DATABASE_URL`; reads use `DATABASE_READER_URL` in Go. PgBouncer limits
the server pool independently of client concurrency. The application also supports
`DATABASE_URL`/`DATABASE_READER_URL` in both REST and gRPC servers.

For the stated 5,000-read/100-write RPS workload, reads should be routed from the
pool to the replica while writes remain on the primary. PgBouncer provides bounded
database concurrency under 50:1 read bursts. PostgreSQL and application capacity
must be load-tested at the target RPS: the local query-latency benchmark is a
regression check, not proof of 5,000-RPS capacity.

## Before/after

Historical local measurements on PostgreSQL 16 in Docker on Apple M1 Pro:

> These values predate the correction of seed literals in the EXPLAIN scripts.
> They are not verified by the current workload and must not be presented as
> reproducible results until the benchmark is rerun.

| Lookup case | p50 | p95 | p99 | max |
|---|---:|---:|---:|---:|
| Before, no tuning indexes | 8.563 ms | 12.098 ms | 14.331 ms | 36.832 ms |
| After, primary-key, short-code and created-at indexes | 224 µs | 308 µs | 375 µs | 571 µs |

Relative to before:

- p50 improved about 38.2x
- p95 improved about 39.3x
- p99 improved about 38.2x

For the PgBouncer endpoint in a low-concurrency local run:

| Pool case | p50 | p95 | p99 |
|---|---:|---:|---:|
| PgBouncer | 295 µs | 384 µs | 490 µs |

The pool was not faster than direct PostgreSQL in this idle, local comparison.
Its gain is connection multiplexing and bounded database sessions under concurrent
or bursty traffic, not a latency reduction in a warm single stream.

## Query-plan evidence

The previous report showed the following 24-hour created-at plan:

```text
Index Scan using urls_2026_pkey
actual time=3.231..3.231 ms
shared buffers hit=385
Execution Time=3.267 ms
```

and the following plan after adding the `created_at DESC` index:

```text
Index Scan using urls_2026_created_at_idx
actual time=0.006..0.007 ms
shared buffers hit=2
Execution Time=0.024 ms
```

The old report recorded plan cost falling from 2567.02 to 24.65 and execution
time from 3.267 ms to 0.024 ms. Those values must be re-measured using the
corrected seed-backed dates in `db/run-benchmark.sh` before being cited as
evidence.

## Why each gain occurs

1. **Idempotency primary key:** lookup becomes a direct B-tree search instead of
   scanning/joining a 100k-row table.
2. **Global code registry:** a unique B-tree enforces uniqueness across
   partitions and resolves the partition key without scanning every partition.
3. **Created-at index:** recent-time range queries use one ordered index range
   instead of scanning the `urls` primary-key order.
4. **Range partitioning:** PostgreSQL excludes 2027 and default partitions for
   ranges that cannot contain matching 2026 rows.
5. **Read replica:** read-only resolution can be sent to the standby, isolating
   read load from writes.
6. **Connection pool:** PgBouncer transaction pooling reuses 50 server
   connections for up to 1,000 clients and avoids a new PostgreSQL session for
   every request.

## Reproduce

```sh
make db-up
make db-upgrade
make db-seed
DATABASE_URL=postgres://app:app@localhost:5432/urls \
  go run ./db/cmd/latency 2000
make db-bench
```
