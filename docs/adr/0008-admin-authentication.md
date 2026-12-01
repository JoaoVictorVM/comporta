# ADR 0008: Admin token and panel sessions

## Status

Accepted.

## Context

Operators act on the gateway from the CLI and read the panel in a browser. The CLI needs a credential that works in scripts; the browser needs a session that a malicious page cannot use on the operator's behalf.

## Decision

The first start generates a 32-byte random admin token, prints it once and stores only its SHA-256. The CLI sends it as a bearer token. The panel login form posts the token in the body and exchanges it for a session cookie that is `HttpOnly`, `SameSite=Strict`, `Secure` over TLS, valid for 12 hours and never renewed. State-changing session requests require an exact `Origin`. A bearer token does not open pages, a token in a URL is refused, and ten failures from one address in 60 seconds block it for five minutes. A lost token is reset offline, never recreated silently.

## Alternatives

- **Username and password accounts:** familiar, but adds password storage, recovery and policies to a single-operator tool.
- **Token in a query string for the panel:** easy links, but tokens leak into history, logs and referrers.
- **Bearer tokens in the browser:** avoids cookies, but requires storing the token in page script, reachable by any injected code.

## Consequences

- Whoever holds the token is the operator; there are no roles.
- The panel is read only, which limits what a stolen session can change.
- Resetting the token requires stopping the gateway.
