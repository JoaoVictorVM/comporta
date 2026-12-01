# ADR 0004: Durable metering journal

## Status

Accepted.

## Context

Usage records drive budgets, alerts and the operator's view of spend. A process can crash between sending a request to a provider and writing its usage. If the admission were not durable, a crash would hide spend; if results were written synchronously one by one, the disk would bound throughput.

## Decision

Every attempt is admitted durably before the provider is contacted. Completed results go to a journal and are materialized in batches, in one transaction together with daily totals and events. After a crash, a journaled result keeps its exact usage, and an admission without a result produces a conservative recovered record based on the frozen quote, without repeating the provider call. Money is integer microdollars end to end.

## Alternatives

- **Write usage only after the response:** no write before sending, but a crash loses the record and the budget never sees the spend.
- **One synchronous transaction per result:** simplest recovery, but fsync per request caps the request rate on ordinary disks.
- **Floating point money:** easier arithmetic, but rounding drifts across millions of small amounts.

## Consequences

- An attempt that crashed before sending can be charged conservatively; Comporta prefers overcounting to losing spend.
- The guarantees depend on a filesystem that honors sync and locks, which is why network volumes are unsupported.
- Admission adds one durable write to the latency of each attempt.
