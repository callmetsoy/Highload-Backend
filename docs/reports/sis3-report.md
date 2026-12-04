# SIS #3 — Database Tuning Report

## Objective and workload

The target workload is 5,000 reads RPS, 100 writes RPS, p99 < 50 ms, and
100 million stored URLs. Compose provides a PostgreSQL primary, streaming
replica, and PgBouncer in transaction mode.

The seed contains 100,000 rows. It is a test dataset, not a 100-million-row
scale test.

## Schema and optimizations

- `urls` is range-partitioned by `created_at`, with 2026, 2027, and default
  partitions.
- The `(id, created_at)` primary key is compatible with PostgreSQL partitioning.
- Indexes on `(short_code, created_at)`, `created_at`, and the `long_url` digest
  support their respective lookup and time-range queries.
- The global primary key on `short_code_registry` enforces code uniqueness
  across partitions.
- `idempotency_keys(idempotency_key)` has a global primary key and stores a
  request fingerprint.
- `DATABASE_URL` directs writes to the primary; `DATABASE_READER_URL` directs
  URL lookups to the replica. If a just-created URL is missing there, the
  application retries against the primary.
- PgBouncer limits and reuses server connections. It was not faster than a
  direct connection in the low-concurrency local measurement.

## EXPLAIN and benchmark status

Historical local p50/p95/p99 lookup measurements are recorded in the existing
documentation; repeat them against the current schema and configuration before
presenting them as current results. Previously published EXPLAIN plans are not
reproducible: their scripts used dates and codes absent from the seed. The
queries now use seeded values, and the migration checks for duplicate codes
before creating the global registry.

The full EXPLAIN/latency benchmark could not be rerun in this environment
because the Docker daemon was unavailable. No new before/after result is claimed
here. Run the commands below and replace historical figures with fresh
measurements before the defense.

## Reproduction

```sh
make db-up
make db-upgrade
make db-seed
DATABASE_URL=postgres://app:app@localhost:5432/urls \
  go run ./db/cmd/latency 2000
make db-bench
```

`db/cmd/latency` measures sequential lookups after warmup.
`make db-bench` runs `EXPLAIN (ANALYZE, BUFFERS)` before and after adding the
time-range index. It is not a 5,000-RPS load test.

## Limitations and conclusion

The local replica does not provide automatic failover. PgBouncer does not prove
database throughput, and validating 100 million rows or 5,000 RPS requires a
separate scale/load test. The corrected queries make the benchmark reproducible,
but the actual improvement still needs to be measured against a running
database.

Detailed plans and limitations: [database-tuning.md](../database-tuning.md);
defense notes: [sis3-defense-notes.md](../sis3-defense-notes.md). Schema:
[db/init/001_schema.sql](../../db/init/001_schema.sql).
