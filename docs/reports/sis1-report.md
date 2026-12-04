# SIS #1 — System Design Report

## Objective and requirements

The design covers a URL-shortening service with link creation, HTTP redirects,
custom aliases, expiration, and per-link click statistics.

| Requirement | Target |
|---|---:|
| Reads | 5,000 RPS |
| Creates | 100 RPS |
| Stored links | 100 million |
| Redirect latency | p99 < 50 ms |
| Availability | 99.99% |

These are design targets. Local tests do not establish production capacity or
availability.

## Architecture

The public API uses REST so browsers can follow a standard `302 Found` response
and `Location` header without a gRPC-aware client. REST API instances are
stateless and can scale behind a load balancer. The gRPC server remains as a
separate implementation for the SIS #2 protocol comparison.

Redirect flow: Redis cache-aside → PostgreSQL on a cache miss → expiration
check → `302`. Click events are sent asynchronously to Kafka; a worker
deduplicates events and updates PostgreSQL aggregates. PostgreSQL is the source
of truth, and Redis is a rebuildable cache.

## API and data model

| Request | Success | Main errors |
|---|---|---|
| `POST /api/v1/urls` | `201` with code and short URL | `400`, `409`, `503` |
| `GET /{code}` | `302` with `Location` | `404`, `410`, `503` |
| `GET /api/v1/urls/{code}/stats` | JSON count and `updated_at` | `404`, `503` |

Repeating an idempotency key with the same request returns the original link;
reusing it with a different payload returns a conflict. Aliases accept 1–64
ASCII letters, digits, underscores, and hyphens.

`urls` is partitioned by `created_at`. The global
`short_code_registry(short_code PRIMARY KEY)` enforces uniqueness across
partitions and provides the partition key for lookups. Idempotency records store
a request fingerprint. `click_events` deduplicates events, and `url_stats`
stores the aggregate count.

## Capacity estimates

- Steady-state traffic: `5,000 + 100 = 5,100 RPS`.
- At an assumed 95% cache-hit ratio, PostgreSQL receives about 250 redirect
  misses per second, plus writes and statistics updates.
- At 100 creates per second, the service adds 8.64 million links per day and
  reaches 100 million links in about 11.6 days.
- At an assumed 300 bytes per base row, 100 million rows use about 30 GB before
  indexes, WAL, backups, and operating headroom.

The hit ratio, URL sizes, and 2× burst are planning assumptions, not measured
characteristics.

## Failure modes and trade-offs

- Redis failures fall back to PostgreSQL; Kafka failures do not block redirects.
- Click events pass through a bounded in-process queue. Queue overflow, process
  failure, or prolonged Kafka unavailability can lose statistics events; losses
  are exposed through `/metrics`. This favors redirect availability over
  lossless accounting.
- A read-after-write miss on a lagging replica is retried against the primary.
- The local streaming replica does not provide automatic failover.

## Status and validation

The design and main REST paths are implemented. The 99.99% availability target,
p99 at 5,000 RPS, and 100-million-link scale have not been proven; doing so
requires a full load test, failure-injection tests, and a production-like
deployment.

Detailed specification: [system-design.md](../system-design.md). Implementation:
[REST server](../../internal/restsvc/server.go),
[domain service](../../internal/domain/url_service.go), and
[PostgreSQL store](../../internal/domain/postgres_store.go).
