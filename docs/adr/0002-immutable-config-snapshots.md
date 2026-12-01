# ADR 0002: Immutable configuration snapshots

## Status

Accepted.

## Context

Comporta reloads `comporta.yaml` while requests are in flight. A request reads many settings over its life: the app, its allowed models, limits, policies, fallback chain, cache and detection modes. If those values changed halfway, one request could be admitted under one budget and settled under another, or authenticated for an app that no longer exists by the time it is forwarded.

## Decision

A valid file becomes one immutable snapshot with a monotonically increasing generation. Each request captures the snapshot once, at its start, and reads every setting from it until it ends. A reload builds and validates a complete candidate and publishes it with a single atomic pointer swap. An invalid candidate is rejected as a whole and the previous snapshot stays in force. Fields that need a restart (`data_dir`, listener binds and ports) make the whole candidate invalid when they change.

Components that keep state across requests (limits, cache, loop guard, telemetry) compare generations, so state built under an older snapshot is never applied to a newer one.

## Alternatives

- **Mutable shared configuration behind a lock:** cheaper to write, but every read must take the lock and a request can still see two versions across reads.
- **Applying valid parts of an invalid file:** convenient, but an operator can no longer tell which protections are active. Rejecting the whole file keeps the answer simple: the last valid file.
- **Restart on every change:** drops in-flight streams and loses in-memory windows.

## Consequences

- A reload never changes the rules of a request already running; the new rules apply to the next request.
- Memory holds one extra snapshot during a swap, and long requests keep their old snapshot alive until they end.
- Every component that caches derived state must check the generation, which the cache and limits do explicitly.
