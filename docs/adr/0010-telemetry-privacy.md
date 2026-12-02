# ADR 0010: Telemetry without content or identity

## Status

Accepted.

## Context

Operators want metrics and traces in their existing tools. Those tools are often shared, retained for long periods and less protected than the gateway's data directory. Labels and attributes are also a classic channel for accidental leaks.

## Decision

Prometheus metrics use closed label sets (app, model, outcome, block type, scope) and never a user identifier or pseudonym. Traces are off by default; when on, each request becomes one trace with one span per pipeline stage and an attribute allowlist that follows the GenAI semantic conventions for model and token counts and never sets content attributes. Logs are structured and carry no content and no raw identifiers. Metrics are served only on the admin listener, behind the admin token. A privacy canary sends marked traffic and fails if a marker reaches metrics, traces or logs.

## Alternatives

- **Per-user metrics:** useful for dashboards, but turns the metrics store into a per-person activity log with unbounded cardinality.
- **Content attributes in traces behind a flag:** handy for debugging, but a flag that is easy to leave on.

## Consequences

- Per-user questions are answered by `comporta usage` and the panel, which read the private database.
- Telemetry exports can fail or drop data without blocking requests; losses are counted.
