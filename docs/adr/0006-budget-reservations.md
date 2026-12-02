# ADR 0006: Budget reservations before sending

## Status

Accepted.

## Context

The cost of an LLM call is known only after the provider answers. Checking the budget against past spend alone lets many concurrent requests pass the check together and overspend by their sum.

## Decision

Each attempt reserves its worst-case cost (input estimate plus capped output at the highest applicable rates) against every applicable limit, for the app and for the user, atomically, before it is sent. A refusal reserves nothing. Settlement replaces the reservation with the real cost; a release returns it. With reservations, concurrent spend can exceed a budget by at most the difference between real and reserved cost of the calls in flight, and the test suite asserts that the overshoot never passes the largest reservation in flight, also with 500 concurrent calls repeated 100 times.

## Alternatives

- **Check spend only:** no reservation bookkeeping, but unbounded overshoot under concurrency.
- **Serialize all calls of an app:** exact, but destroys throughput and streaming.
- **Reserve a fixed amount per call:** simple, but either too small to protect or too large to admit legitimate traffic.

## Consequences

- A budget can refuse a request while other calls are still in flight, even if their real cost would have left room; the error says the refusal came from reservations.
- An attempt whose settlement could not be confirmed stays reserved and is counted as spent after recovery.
- Property tests check conservation between used, reserved and released amounts.
