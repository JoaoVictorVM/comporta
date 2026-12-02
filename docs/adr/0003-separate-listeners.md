# ADR 0003: Separate proxy and admin listeners

## Status

Accepted.

## Context

Comporta serves two audiences. Apps send model traffic with app keys. Operators read usage, pause apps, delete users and look at the panel with the admin token. Exposing both on one port makes every admin route reachable by anyone who can reach the proxy, and a routing mistake becomes a privilege escalation.

## Decision

The binary opens two listeners: the proxy listener serves only the exact model routes of each provider format, and the admin listener serves the admin API, the panel, `/metrics` and health. Each listener has its own route table; neither falls back to the other. Both default to loopback. They are bound together at startup: if the second bind fails, the first is closed, so the service is never half available. Both enforce a Host allowlist against DNS rebinding.

## Alternatives

- **One listener with path prefixes:** simpler deployment, but admin routes become reachable from the app network and depend on every prefix check being right.
- **A separate admin binary:** stronger isolation, but two processes must share the data directory and its locks, and the panel would need a second deployment.

## Consequences

- Operators can publish the proxy port to apps and keep the admin port on loopback or a private network.
- Tests check that admin routes, the panel and metrics never answer on the proxy listener.
- Two ports must be configured and kept free.
