# SIS #4 — Scale-out and resilience

## What is implemented

- REST redirects use a Redis cache-aside lookup. Cache read/write errors fall
  back to PostgreSQL; cache TTL is capped by link expiry.
- Redirect requests enqueue click events to a bounded in-process queue. A full
  queue or unavailable Kafka does not block the redirect; dropped event counts
  are exposed at `GET /metrics`.
- The Kafka consumer stores events and updates aggregate click counts in one
  PostgreSQL transaction. `click_events.event_id` makes replay idempotent.
- PostgreSQL remains the source of truth. The short-code registry gives a
  globally unique lookup key across date partitions; generated codes come from
  the database sequence.
- API and worker containers are described in [k8s/url-shortener.yaml](../k8s/url-shortener.yaml).
  The API HPA scales from 2 to 10 replicas using CPU and memory utilization.
  The HPA requires a cluster metrics API (usually metrics-server).
- Redis and Redpanda are available in Compose for local testing.

The asynchronous click path is intentionally best-effort at request time:
redirect availability wins over exact click accounting when the bounded queue
is full or Kafka is unavailable. The dashboard signal is
`click_events_dropped_total` plus `kafka_publish_dropped_total`; event
processing lag should also be monitored from Kafka consumer-group lag. If
lossless accounting is required, use a durable local outbox or synchronously
confirm Kafka publication and accept its latency/availability cost.

## Run locally

Apply the SIS #4 schema changes to an already-created database, then seed data:

```sh
make db-up
make db-upgrade
make db-seed
```

In separate terminals:

```sh
DATABASE_URL=postgres://app:app@localhost:5432/urls \
DATABASE_READER_URL=postgres://app:app@localhost:5433/urls \
REDIS_ADDR=localhost:6379 KAFKA_BROKERS=localhost:19092 \
  go run ./cmd/rest
```

```sh
DATABASE_URL=postgres://app:app@localhost:5432/urls \
KAFKA_BROKERS=localhost:19092 go run ./cmd/click-worker
```

The handler uses `DATABASE_URL` directly if `DATABASE_READER_URL` is empty.
Redis and Kafka are optional for process startup. If Redis is unavailable, the
API continues with PostgreSQL; without Kafka, redirects still work but click
events are not counted.

## Load test

The k6 scenario warms the cache with one created link, then performs redirect
requests at a constant arrival rate. It checks the required p99 < 50 ms target,
less than 1% failed requests, and no dropped iterations:

```sh
BASE_URL=http://localhost:8080 TARGET_RPS=100 DURATION=30s \
  k6 run --summary-export=loadtest/summary.json loadtest/redirects.js
```

Increase to the SIS #1 read target after the lower-rate run:

```sh
BASE_URL=http://localhost:8080 TARGET_RPS=5000 DURATION=60s \
  k6 run --summary-export=loadtest/summary-5000rps.json loadtest/redirects.js
```

Do not treat a run as valid if k6 reports dropped iterations: that indicates
the load generator could not sustain the requested arrival rate. Record the
machine/cluster size, cache state, request rate, error rate, p50/p95/p99 and
the two event-drop counters with each result. A local Docker run does not
prove the 100-million-row or production availability targets.

### Local smoke measurement

The script was run against the in-memory REST server at 5,000 redirect
iterations/s for 10 seconds. It reported 4,998 HTTP requests/s, p95 110 µs,
p99 254 µs, 0% failed requests and 0 dropped iterations. This confirms the
handler and generator work at the requested arrival rate in this local
configuration; it is **not** a SIS #4 capacity result because PostgreSQL,
Redis, Kafka, the click worker, and the 100-create/s workload were not active.
The Docker daemon was unavailable in this run, so the data-service path still
needs a full-stack measurement.

## Bottleneck analysis

The provided scenario measures service-side redirect response latency, not
browser-to-destination time. Capture API process CPU/memory, PostgreSQL
connections/CPU/IO, Redis hit rate/latency, Kafka consumer lag, and dropped
event counters during the same run. Interpret the results as follows:

| Observation | Likely bottleneck | Next check |
|---|---|---|
| p99 rises with API CPU near its limit; cache lookups remain fast | API CPU or too few replicas | HPA events, Go CPU profile, request validation/JSON work |
| Redis response time rises or Redis errors increase | Cache saturation/network | Redis CPU/memory/evictions and connection limits |
| API latency rises with PostgreSQL pool saturation | Cache misses or DB lookup path | Cache hit ratio, pool wait time, `EXPLAIN (ANALYZE, BUFFERS)` |
| Redirect latency is stable but click drops/consumer lag increase | Kafka or worker throughput | Queue drop metric, broker health, consumer lag, DB aggregate writes |
| k6 dropped iterations but service metrics are healthy | Load-generator ceiling | Run k6 on another host and increase VUs/CPU |
| 5,000 RPS run passes only with warm cache | Cold-start/DB miss-path risk | Repeat cold-cache and hot-key runs; retain the miss-path budget |

In the local smoke run, the in-memory handler stayed below the 50 ms p99 goal
with no request-generation drops. This points to the backing cache/database,
Kafka publication/worker lag, and deployment scaling—not this handler-only
path—as the remaining unmeasured bottlenecks. No full SIS #4 benchmark result
is claimed until the commands above are run on a known environment and the
captured resource metrics are recorded.

## Local Kubernetes deployment

`k8s/local-dependencies.yaml` provides a disposable single-instance PostgreSQL,
Redis, and Redpanda stack for Minikube. It is for local verification only:
PostgreSQL uses `emptyDir`, the credentials are development-only, and none of
the stateful services has HA or persistent storage.

```sh
minikube start --driver=docker --cpus=4 --memory=4096 --addons=metrics-server
docker build -t url-shortener:latest .
minikube image load url-shortener:latest
kubectl create configmap postgres-init \
  --from-file=001_schema.sql=db/init/001_schema.sql \
  --from-file=002_seed.sql=db/seed.sql \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl create secret generic url-shortener-secrets \
  --from-literal=database-url=postgres://app:app@postgres:5432/urls \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f k8s/local-dependencies.yaml
kubectl rollout status deployment/postgres --timeout=300s
kubectl rollout status deployment/redis --timeout=180s
kubectl rollout status deployment/redpanda --timeout=300s
kubectl apply -f k8s/url-shortener.yaml
kubectl rollout status deployment/url-shortener --timeout=240s
kubectl rollout status deployment/url-click-worker --timeout=240s
kubectl get hpa,pods
kubectl port-forward service/url-shortener 8080:80
```

In another terminal, run the load test from the host:

```sh
BASE_URL=http://localhost:8080 TARGET_RPS=1500 DURATION=45s \
  k6 run loadtest/redirects.js
```

`kubectl port-forward service/...` selects a single backing pod; it does not
simulate a load balancer distributing requests across replicas. For a
cluster-wide capacity test, run the load generator inside the cluster against
the Service DNS name or use a real ingress/load balancer.

For durable environments, deploy PostgreSQL, Redis, and Kafka separately (or
use managed services), update the dependency ConfigMap, and create a Secret
with production credentials. The application manifest intentionally keeps
these stateful services outside its API/worker Deployments. Do not use the
local dependency manifest in production.
