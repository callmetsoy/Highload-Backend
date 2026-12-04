# SIS #1 — URL Shortener System Design

## 1. Scope and status

This document describes the target design for the requirements below and
distinguishes implemented prototype behavior from production targets. The
repository implements REST URL creation, redirects, expiration checks,
statistics, Redis cache-aside and asynchronous Kafka click processing. The
Kubernetes manifests configure the API and worker, while PostgreSQL, Redis and
Kafka remain separately provisioned dependencies.

The public API uses REST over HTTP. Browsers can follow an ordinary HTTP
redirect (`302` with a `Location` header) without a gRPC-aware client. gRPC is
not selected for the public redirect path: it would add protocol complexity
without improving the browser redirect workflow. This is a functional decision,
not a claim that REST is faster than gRPC. The current benchmark files do not
provide an end-to-end REST-versus-gRPC result for this service.

## 2. Functional requirements

| ID | Requirement | Design behavior |
|---|---|---|
| FR-1 | Create a short URL | `POST /api/v1/urls` persists a generated short code and destination URL. |
| FR-2 | Redirect to the original URL | `GET /{code}` resolves the code and returns `302 Found` with `Location`. |
| FR-3 | Custom alias | An alias is used as the short code and is rejected with `409 Conflict` if already assigned. |
| FR-4 | Link expiration | Expired links return `410 Gone`; cache TTL must not extend past the link's expiry. |
| FR-5 | Count redirects | The redirect path emits a click event; consumers aggregate counts asynchronously. |
| FR-6 | Per-link statistics | `GET /api/v1/urls/{code}/stats` returns the aggregated redirect count and its update time. |

Statistics are eventually consistent, with a design target of no more than
60 seconds of processing lag. The requirements do not specify whether every
click must be counted during an event-pipeline outage; this design prioritizes
redirect availability and reports degraded statistics when events cannot be
published. If accounting must be lossless, that guarantee and its latency/
availability trade-off must be added explicitly.

## 3. Non-functional requirements

| Requirement | Target |
|---|---:|
| Read traffic | 5,000 RPS |
| Write traffic | 100 RPS |
| Read/write ratio | 50:1 |
| Redirect latency | p99 below 50 ms |
| Stored links | 100 million |
| Availability | 99.99% |
| Code invariant | One short code maps to exactly one destination URL |

The latency target is interpreted as service-side time from request acceptance
to the redirect response, excluding the user's network to the service and the
destination website's response time.

## 4. Architecture

```mermaid
flowchart LR
    Browser[Browser / API client] --> Edge[Load balancer]
    Edge --> API[Stateless REST API instances]

    API -->|GET code: cache lookup| Redis[(Redis cache)]
    Redis -->|miss| API
    API -->|miss fallback / stats| Readers[(PostgreSQL read replicas)]
    API -->|create / idempotency| Primary[(PostgreSQL primary)]
    Primary --> Standby[(HA standby)]

    API -->|URL change CDC| CDC[CDC connector]
    CDC --> Kafka[(Kafka)]
    API -.->|redirect click event| Kafka
    Kafka --> Worker[Stats workers]
    Worker --> Stats[(PostgreSQL aggregate table)]
    Worker -->|warm or invalidate URL cache| Redis
    Stats --> Readers
```

### Request flows

1. **Create:** validate request → check idempotency key → insert URL and
   globally unique code in one transaction → populate or invalidate Redis →
   return `201 Created`.
2. **Redirect:** look up `url:{code}` in Redis → on miss, query PostgreSQL and
   populate Redis → reject an expired link → emit a click event without
   synchronously updating the URL row → return `302` with `Location`.
3. **Statistics:** query the PostgreSQL aggregate count. Kafka consumers
   update aggregates transactionally and deduplicate events by event ID.

Redis is a cache, not the source of truth. If Redis is unavailable, redirect
requests fall back to PostgreSQL. A cache miss after creation must be resolved
against the primary or otherwise preserve read-after-write behavior; an
asynchronous replica alone can temporarily return a false not-found result.

CDC is provided by a WAL/logical-decoding connector (for example, Debezium),
not by PostgreSQL directly pushing rows to Kafka. URL change events support
cache invalidation or warming. Redirect click events are a separate stream;
they should not update a PostgreSQL counter row synchronously on every click.

## 5. Capacity estimates

These are planning estimates, not measured production capacity. They must be
validated with a load test on the selected deployment sizes.

### Request and cache load

- Steady request rate: `5,000 reads/s + 100 creates/s = 5,100 RPS`.
- At a proposed 95% redirect-cache hit ratio, Redis handles about
  `5,000 × 0.95 = 4,750` reads/s and PostgreSQL handles about 250 redirect
  misses/s, in addition to 100 creates/s and batched stats writes.
- At a 2× burst, plan for 10,000 redirects/s and 200 creates/s; with the same
  hit ratio, about 500 redirect misses/s reach PostgreSQL.
- The 95% hit ratio and 2× burst are design targets/assumptions, not values
  supplied by the requirement. Validate them using a representative hot-key
  distribution and cold-cache test.

### Stored data

At 100 creates/s continuously, the service creates `8.64 million` links/day.
It would reach 100 million links in about 11.6 days. Therefore, 100 million
must be clarified as an expected inventory/retention point or the sustained
write rate must be lower.

For a rough disk estimate, assume an average 200-byte destination URL and
100 bytes of row metadata: `100M × 300 bytes ≈ 30 GB` of base row data. Allowing
1.5–2× for indexes, tuple overhead and fragmentation gives roughly 45–60 GB on
the primary, before WAL, backups and operational headroom. A full replica
requires comparable storage. Measure actual table and index sizes with
`pg_total_relation_size` using representative URLs before choosing disk sizes.

### Click events

If each redirect produces one 128-byte logical event, 5,000 events/s is about
55 GB/day before compression. With Kafka replication factor 3 and 24-hour
retention, that is approximately 166 GB of broker storage, before protocol and
index overhead. Set retention and event size from the actual stats freshness,
replay and loss-recovery requirements.

### Latency budget

One proposed p99 budget for the cache-miss redirect path is:

| Component | Budget |
|---|---:|
| Load balancer and API routing/validation | 5 ms |
| PostgreSQL lookup on cache miss | 20 ms |
| Redirect response construction | 5 ms |
| Safety margin | 20 ms |
| **Total** | **50 ms** |

A Redis hit should use no more than 5 ms of backend time. Click-event
publication must be asynchronous or strictly bounded so that Kafka delays do
not consume the redirect latency budget. If event publication is best-effort,
record publish failures and expose them as a statistics degradation signal.

## 6. API contract

### Create a link

`POST /api/v1/urls`

```http
Content-Type: application/json
Idempotency-Key: 8b19c8b3-...
```

```json
{
  "long_url": "https://example.com/article",
  "custom_alias": "article",
  "expires_at": "2027-01-01T00:00:00Z"
}
```

`custom_alias` and `expires_at` are optional. A repeated idempotency key with
the same request returns the original result. Reusing the key with a different
request returns `409 Conflict`.
Custom aliases are limited to 1–64 ASCII letters, digits, underscores or
hyphens so each code maps to one safe path segment.

Success (`201 Created`):

```json
{
  "short_code": "article",
  "short_url": "https://short.ly/article",
  "expires_at": "2027-01-01T00:00:00Z"
}
```

Errors: `400 Bad Request` for invalid fields, `409 Conflict` for a taken alias
or an idempotency-key payload conflict, and `503 Service Unavailable` when a
required write dependency is unavailable. Do not return `201` until the URL
transaction commits.

### Redirect

`GET /{code}` returns `302 Found` and a `Location: <long_url>` header. An
unknown code returns `404 Not Found`; an expired code returns `410 Gone`.
`302` is preferred over a cacheable `301` so browsers and intermediaries do not
skip future service requests and their redirect accounting.

### Statistics

`GET /api/v1/urls/{code}/stats`

```json
{
  "short_code": "article",
  "click_count": 1234,
  "updated_at": "2026-11-28T04:20:00Z"
}
```

Unknown codes return `404 Not Found`. `updated_at` makes the eventual
consistency of the aggregate visible to clients.

## 7. Data model and indexes

- **`urls`**: `id`, `created_at`, `long_url`, `expires_at`, `custom_alias`.
  Partition by `created_at` for retention and time-range maintenance. Use a
  composite primary key `(id, created_at)` where required by PostgreSQL
  partitioning.
- **`short_code_registry`**: `short_code PRIMARY KEY`, `created_at`. Insert in
  the same transaction as `urls`. This global registry guarantees uniqueness
  across partitions and supports resolving a code to the partition key.
- **`idempotency_keys`**: `idempotency_key PRIMARY KEY`, request fingerprint,
  `short_code`, created/expiry timestamps. Persist atomically with link
  creation; expire old keys according to the retry window.
- **`url_stats`**: `short_code PRIMARY KEY`, aggregate click count and
  `updated_at`. Updated by idempotent consumers.

Indexes:

- Unique B-tree on `short_code_registry(short_code)`.
- Primary key on `idempotency_keys(idempotency_key)`.
- Primary key on `url_stats(short_code)`.
- Index on `urls(expires_at)` for expiry cleanup, if cleanup scans are needed.
- Partition key/indexes chosen for retention and observed query plans.

Do not rely on `UNIQUE (short_code, created_at)` on a partitioned `urls` table
to enforce global code uniqueness: it permits the same code in different
partitions. The registry table is the global uniqueness mechanism.

## 8. Caching strategy

- Cache-aside key: `url:{short_code}` → destination URL and expiry timestamp.
- On miss, resolve from PostgreSQL, check expiration, then populate Redis.
- Cache TTL is bounded by both a normal cache TTL (initial target: 1 hour) and
  the link's remaining lifetime.
- On create, populate/invalidate the cache after commit. CDC invalidates entries
  if URL data changes outside the API.
- Cache statistics separately, if needed, with a short TTL (initial target:
  10 seconds); the database aggregate remains authoritative.
- Use request coalescing for hot misses and bounded negative caching for
  unknown codes to reduce stampedes.
- If Redis is unavailable, bypass it and read PostgreSQL; alert on fallback
  load. Do not treat Redis data as durable.

## 9. Scaling strategy

- **API:** horizontal scaling of stateless REST instances behind a load
  balancer; health checks remove unhealthy instances. Start with instances
  across at least two availability zones and scale on CPU, request queueing
  and p95/p99 latency.
- **PostgreSQL:** primary for writes, HA standby for failover, read replicas
  for cache misses and stats reads. Scale vertically first; add read capacity
  with replicas. Partition URL data for retention/maintenance, not as a
  substitute for indexing or global uniqueness.
- **Redis:** highly available deployment; shard only when measured memory or
  throughput requires it. Size from hot-set size and measured bytes per entry.
- **Kafka/workers:** partition click events by `short_code`; scale consumers
  horizontally in a consumer group based on consumer lag. Batch aggregate
  updates and make consumers idempotent.

The exact machine sizes and replica counts cannot be derived from RPS alone;
they require representative load tests and a selected hosting environment.

## 10. Failure modes and mitigations

| Failure | Expected behavior / mitigation |
|---|---|
| Redis unavailable | Continue via PostgreSQL; alert and protect the database with connection limits and rate controls. |
| Cache miss storm / hot code | Request coalescing, bounded DB pools, cache warming and per-key monitoring. |
| Read replica lag | Use primary for read-after-write and expiry-sensitive misses; monitor replication lag. |
| PostgreSQL primary failure | Promote HA standby automatically; API retries only safe/idempotent operations with bounded deadlines. |
| Kafka unavailable or lagging | Redirects continue; count publication failures and expose stats lag. Recover/replay retained events when possible. |
| Duplicate/replayed events | Give every event an ID; consumers deduplicate before applying aggregate increments. |
| Worker failure | Kafka retains events for replay; alert on lag and scale/restart consumers. |
| Expired link remains cached | TTL is capped by `expires_at`; check expiry before redirect even on a cache hit. |
| Region/AZ outage | Multi-AZ API and data services; backups/PITR for recovery. Define and test RPO/RTO with the service owner. |

99.99% availability permits about 52.6 minutes of unavailability per year.
The local Docker Compose setup is for development/benchmarks and does not
provide production-grade automatic failover or prove this SLO.

## 11. Validation plan

1. Load-test a warm cache, cold cache, hot-key skew and 2× burst at 5,000
   redirects/s plus 100 creates/s; record throughput, errors, p50/p95/p99 and
   resource utilization.
2. Test with 100 million representative links (or a scale model whose query
   plans and working set are justified); measure cache hit ratio and database
   read/write load.
3. Run `EXPLAIN (ANALYZE, BUFFERS)` for code resolution, idempotency lookup,
   expiry cleanup and statistics queries.
4. Inject Redis, replica, primary, Kafka and worker failures; verify redirect
   behavior, recovery, stats lag and alerts.
5. Revisit the estimates using actual row/index sizes and observed request
   distributions.

## 12. Current repository coverage

The REST server now implements URL creation, redirects, expiration checks,
statistics, Redis cache-aside, and bounded asynchronous Kafka publication. A
separate worker deduplicates click events and updates aggregates in PostgreSQL.
The click queue is in-memory and bounded, so events may be lost when it fills or
Kafka remains unavailable; this favors redirect availability over lossless
accounting. Redis errors fall back to PostgreSQL, and a just-created URL falls
back to the primary if the read replica has not caught up.

The Kubernetes manifests include the API, click worker, and CPU/memory HPA, but
expect PostgreSQL, Redis and Kafka to be provisioned separately. Compose is a
local development stack, not production HA. The database and k6 benchmarks
remain local validation tools; they do not prove the 5,000 RPS, 100-million-row
or 99.99% availability targets.
