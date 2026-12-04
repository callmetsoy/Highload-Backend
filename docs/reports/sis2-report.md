# SIS #2 — Protocol Implementation Report

## Objective

Compare REST/JSON and gRPC/Protobuf for short-link creation, including latency,
serialized request size, idempotency, and client timeout/retry behavior.

## Implementation

- REST: `POST /api/v1/urls`, listening on `:8080`.
- gRPC: `CreateShortUrl`, listening on `:9090`; contract:
  [proto/urls.proto](../../proto/urls.proto).
- Both interfaces use the same domain logic.
- Requests support an idempotency key. The gRPC client retries up to three
  times for retryable status codes, with a 500 ms deadline per attempt. The
  REST client has a 5-second HTTP timeout but no automatic retries.

## Local benchmark results

The latest `make bench` run was on an Apple M1 Pro. Both servers used the
in-memory store; PostgreSQL was not involved. Latencies are for the local
create path.

| Transport | p50 | p95 | p99 |
|---|---:|---:|---:|
| REST/JSON | 66 µs | 107 µs | 163 µs |
| gRPC/Protobuf | 77 µs | 126 µs | 199 µs |

Serialized request sizes:

| Format | Bytes |
|---|---:|
| JSON | 114 |
| Protobuf | 82 |

In this run, REST had lower latency and the Protobuf payload was 32 bytes
(about 28%) smaller. This is one local result, not evidence that REST is
generally faster than gRPC. Network conditions, database access, concurrency,
and retries can change the outcome.

## Interpretation limits

- Retry behavior differs: gRPC retries, REST does not. No retries were needed
  during the successful local run.
- The latency benchmark measures creation, not redirects or the target
  5,000-RPS workload.
- The assignment screenshot specifies Java, while this repository is written
  in Go. If the language requirement is strict, a separate Java port is needed.

## Reproduction

Start `make run-rest` and `make run-grpc` in separate terminals, then run:

```sh
make bench
```

Benchmark code: [benchmark/latency_test.go](../../benchmark/latency_test.go)
and [benchmark/payload_test.go](../../benchmark/payload_test.go). Client
policies: [gRPC client](../../internal/grpcsvc/client.go) and
[REST client](../../internal/restsvc/client.go).
