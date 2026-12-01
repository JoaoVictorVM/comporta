# Benchmarks

Comporta sits in the path of every model call, so the time it adds matters. This page states how that time is measured, on what hardware, and the latest approved result. CI measures it on every pull request and fails when a target is missed; the table below is updated only from a run of an approved commit, with its raw report as a workflow artifact.

## Targets

| Path | Target |
|---|---|
| JSON (non-streaming) | Added p95 latency below 5 ms |
| Streaming | Added p95 time to first byte below 10 ms |
| Both | 200 requests per second for 5 minutes, zero errors, no dropped iterations |

"Added" means the gateway's p95 minus the provider's p95, measured on the same runner with the same payload. A negative difference is reported as measured, never rounded to zero.

## How it is measured

- `tests/performance` starts the fake provider and a real `comporta serve` process on loopback ports, with durable SQLite metering on a temporary data directory, one app with limits far above the load, and sensitive data detection at its default.
- `tests/performance/gateway.js` is a k6 scenario at a constant arrival rate of 200 iterations per second: 30 seconds of warm-up, then 5 measured minutes. Only the measured phase counts.
- Each mode (JSON and streaming) runs twice: straight at the fake provider, then through the gateway with an app key. The JSON target uses `http_req_duration`; the streaming target uses `http_req_waiting`, the time to the first byte.
- The report records the commit, Go and k6 versions, operating system, kernel, runner, CPU, payload size, request counts and percentiles. `go run ./cmd/qualitygate k6` fails on a missed target, a failed request, a dropped iteration, a request count more than 0.5% off, or a missing or non-finite value.

Locally: `task k6` (needs k6 on `PATH`), or `task k6 DURATION=1m` for a quicker check.

## Microbenchmarks

`quality/benchmarks.yaml` declares the CPU-bound benchmarks compared on every pull request: limit reservation, loop guard checks, JSON parsing and patching, SSE framing, identity, cache lookup and capture, sensitive data scanning and telemetry observation. Base and head run alternately on the same runner, 10 samples each, and benchstat compares them. A regression above 10% fails: in time only when benchstat finds it significant, and in bytes or allocations per operation always. A benchmark missing on one side fails as an incompatible baseline.

Locally: `task bench-compare BASE=main`.

## Concurrency

The budget guarantee is measured, not assumed: 500 concurrent calls at one per-user budget, repeated 100 times against the real limit state, must never spend more than the budget plus the largest reservation in flight, and must leave nothing reserved. The same guarantee is checked with two replicas sharing Postgres and Redis.

## Latest approved result

| Path | Provider p95 | Gateway p95 | Added p95 | Target |
|---|---|---|---|---|
| JSON, latency | pending | pending | pending | < 5 ms |
| Streaming, time to first byte | pending | pending | pending | < 10 ms |

Pending the first run of the performance workflow on an approved commit.

## Limits of these numbers

- GitHub-hosted runners are shared virtual machines. The numbers show the order of magnitude and catch regressions; they are not a promise for your hardware.
- The fake provider answers immediately, so the measurement isolates the gateway. Real providers add hundreds of milliseconds that these targets do not include.
- Storage latency depends on the disk. Durable metering syncs SQLite, so slow or network disks increase the added latency.
