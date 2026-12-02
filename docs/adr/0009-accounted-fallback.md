# ADR 0009: Fallback attempts are accounted one by one

## Status

Accepted.

## Context

When a model cannot answer, trying the next model in a chain keeps the app working. Each attempt can cost money, and a streaming response that already reached the client cannot be retried without the client seeing two answers.

## Decision

A fallback chain lists up to four models. Each attempt is admitted, reserved and settled on its own, with the request rate counted once per logical request. A model is never called twice for the same request and there is no backoff. Fallback happens only before the first byte of the response reaches the client; after that, the error is passed through. Every transition is journaled and recovery replays it idempotently.

## Alternatives

- **Retry the same model with backoff:** helps with transient errors but multiplies spend and latency, and duplicates what SDKs already do.
- **One reservation for the whole chain:** simpler, but either reserves the most expensive model for every request or under-reserves.
- **Fallback after streaming started:** more resilient, but the client would receive a mixed or repeated answer.

## Consequences

- The usage journal shows every attempt and why the chain moved on.
- A slow provider still costs its timeout before the next model is tried.
- Budgets protect the chain as a whole, since each attempt must be admitted.
