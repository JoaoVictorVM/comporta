# ADR 0011: Transient sensitive data detection

## Status

Accepted.

## Context

Prompts can carry CPF and CNPJ numbers, payment cards, emails, phone numbers and credentials. Operators want to know how often this happens, to replace the values before they reach the provider, or to refuse requests that contain secrets. Detection itself must not become a new place where those values are stored.

## Decision

Detection runs in the gateway's memory on the content fields of each request format, with check-digit validation where the data type has one. Modes per app and data type are `off`, `detect`, `redact` and `block`. Redaction replaces values with numbered placeholders bound to a per-request nonce; optional rehydration restores them in non-streaming responses. The reverse map lives only for the request and is never logged or persisted. Only counts per category reach events and records. The default stays `off` unless the published benchmark shows the added latency fits the product target.

## Alternatives

- **An external DLP service:** broader detection, but sends the content to a third party, which defeats the purpose.
- **Persisting detected values for audit:** helpful for investigations, but creates a store of exactly the data being protected.

## Consequences

- Detection adds CPU time per request, measured by benchmarks.
- False positives and negatives exist; the corpus and its published rates make them visible.
- Streaming responses cannot be rehydrated, and clients are told so by a header.
