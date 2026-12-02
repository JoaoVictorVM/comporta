# ADR 0005: HMAC pseudonyms for end users

## Status

Accepted.

## Context

Per-user limits and usage need a stable identifier for each end user, but the raw identifier an app sends can be an email, a document number or an internal ID that links to a person. Storing it would turn the usage database into a list of people.

## Decision

The raw identifier lives only inside the request. Before anything is stored, it becomes an HMAC-SHA-256 pseudonym with a 32-byte key kept in `hmac.key` in the data directory, scoped by app so the same person in two apps gets two pseudonyms. Anonymous traffic uses a separate domain. Emails and Brazilian document numbers are refused as identifiers. The key is generated once, never replaced silently, and protected like the app keys.

## Alternatives

- **Plain SHA-256 of the identifier:** stable without a key, but identifiers are guessable, so a list of candidates reverses the hash.
- **Encrypting the identifier:** reversible, which means a leaked key exposes identities; the gateway never needs the original back.
- **No per-user state:** private, but per-user limits and deletion would be impossible.

## Consequences

- A leaked database alone does not reveal who the users are; it takes the database, the key and a list of candidates.
- Losing the key breaks the continuity of per-user history; `serve --reset-user-history` unlinks the old history explicitly.
- Deleting a user works by recomputing the pseudonym from the identifier the operator provides.
