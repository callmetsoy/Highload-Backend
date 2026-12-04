# SIS #4 — Scale-Out and Resilience Report

## Objective

Extend the URL shortener with caching, asynchronous Kafka processing, failure
handling, Kubernetes deployment with HPA, and a load test.

## Implemented components

1. **Redis cache-aside.** URLs are read from Redis; a miss or Redis error falls
   back to PostgreSQL. Cache TTL never exceeds the link's expiry.
2. **Kafka/Redpanda click events.** The redirect handler enqueues events into a
   bounded in-process queue without waiting for Kafka. A background publisher
   batches messages; a separate worker transactionally records event IDs and
   updates `url_stats`. Replayed events do not increment the count twice.
3. **Resilience.** Redis operations have short timeouts; API SQL operations have
   deadlines; publication retries are bounded; readiness checks the primary.
   Drop counters are exposed at `GET /metrics`.
4. **Containers and Kubernetes.** The Dockerfile builds the API and worker. The
   manifest includes API/worker Deployments, a Service, probes, a
   PodDisruptionBudget, and a CPU/memory HPA with 2–10 API pods.
5. **Load test.** `loadtest/redirects.js` checks the 302 response, `Location`,
   p99 < 50 ms, request failure rate, and dropped iterations.

## Minikube deployment and load-test results

The application and dependencies were deployed to a single-node Minikube
cluster (Kubernetes 1.37.0, 4 CPUs, 4 GiB, metrics-server enabled). PostgreSQL
16, Redis 7, and Redpanda 24.2.18 ran alongside two initial API replicas and
one click worker. All pods became Ready. A seeded-link request returned HTTP
302, and the worker persisted the asynchronous click to PostgreSQL.

| Configured rate | Duration | Actual HTTP rate | p99 | HTTP failures | Dropped iterations |
|---:|---:|---:|---:|---:|---:|
| 1,500/s | 45 s | 1,499.34/s | 7.33 ms | 0% | 0 |
| 3,000/s | 60 s | 2,995.95/s | 14.48 ms | 0% | 213 |

The second k6 command exited unsuccessfully because the no-dropped-iterations
threshold was crossed; its HTTP latency and failure-rate thresholds passed.
During that run HPA observed CPU above its 70% target and scaled the API from
2 to 4, then 8 replicas. This confirms that the Kubernetes HPA was active, not
just declared in YAML.

**Important test limitation:** k6 ran from the host through
`kubectl port-forward service/url-shortener`. That forwards to one selected API
pod rather than load-balancing requests across the Service, so these rates are
not a cluster-wide capacity result. Under this concentrated traffic, the
bounded producer queue dropped click events: PostgreSQL recorded 25,730 of
67,501 redirect iterations in the first run and 47,633 of 179,788 in the
second. This confirms the documented best-effort behavior and shows that the
event pipeline needs more capacity (or a durable outbox) before claiming
lossless click accounting at these rates.

The local dependency manifest uses single replicas and ephemeral PostgreSQL
storage with development credentials. It demonstrates integration and HPA
behavior only; it is not a production-ha configuration. Use
[scale-out.md](../scale-out.md) for reproduction steps and deployment limits.

Instructions and bottleneck-analysis guidance:
[scale-out.md](../scale-out.md). Manifest:
[k8s/url-shortener.yaml](../../k8s/url-shortener.yaml). Load script:
[loadtest/redirects.js](../../loadtest/redirects.js).
