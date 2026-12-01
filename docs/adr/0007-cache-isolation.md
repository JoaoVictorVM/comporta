# ADR 0007: Response cache isolation

## Status

Accepted.

## Context

An exact-match cache saves money only if it answers repeated requests, but a response is private to whoever asked. Serving one user's answer to another user, another app or under a configuration that changed would be both a leak and a correctness bug.

## Decision

The cache key is a SHA-256 over every component that changes the answer, each with its type and length: configuration generation, app, user namespace (the user's pseudonym unless the app opts into sharing), API format, endpoint, provider, model, stream flag, relevant headers and the effective body. Only deterministic requests are cached. A newer configuration generation invalidates every entry. Purging an app advances its epoch, so a capture that started before the purge can never be published. Entries live only in memory, under a global byte budget charged before allocation.

## Alternatives

- **Key on the body only:** more hits, but responses cross users and apps.
- **Persist the cache:** survives restarts, but writes prompt-derived content to disk, which Comporta never does.
- **Per-app memory budgets:** fairer, but more settings and harder to reason about than one global ceiling.

## Consequences

- Sharing between users is an explicit per-app decision.
- Every reload empties the cache, which trades hit rate for never serving an answer under old rules.
- Property tests check isolation, late publication after purge and the memory bound.
