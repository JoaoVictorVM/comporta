# ADR 0012: Distributed coordination with Postgres and Redis

## Status

Accepted.

## Context

A single process keeps limits in memory with SQLite as its journal. Two such processes would each grant the full budget, so a 10 USD daily budget would become 20. Scaling out requires shared state without giving up the overshoot guarantee.

## Decision

In distributed mode, Postgres holds the durable journal, ledger and history, and a standalone Redis holds the projection that admissions decide on. Nothing is sent upstream before an admission is durable in Postgres. Pauses, user deletions, loop guard counts, app keys and the admin credential are shared. The response cache stays local to each replica. A replica count above one with SQLite aborts at start. With Redis unavailable, `fail_closed` refuses with 503; `fail_open` runs degraded and says so.

## Alternatives

- **Postgres only:** one dependency, but row locks on hot budgets become the throughput limit.
- **Redis only:** fast, but Redis persistence is not a durable financial journal.
- **Sticky routing per app:** avoids coordination, but a node failure loses in-flight state and one app cannot scale.

## Consequences

- Operators run two more services and must run `comporta storage migrate`.
- The single-instance overshoot test is repeated with two replicas sharing Redis and Postgres.
- A shared cache is out of scope; hit rates drop as replicas increase.
