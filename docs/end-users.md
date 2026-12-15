# End users

To attribute requests to the people using your app, send an opaque ID. In most SDKs that is one line, and it is the only code change per-user limits need:

```python
client = anthropic.Anthropic(base_url="http://127.0.0.1:8080", api_key=key, default_headers={"X-Comporta-User": user.id})
client = openai.OpenAI(base_url="http://127.0.0.1:8080/v1", api_key=key, default_headers={"X-Comporta-User": user.id})
```

The ID is read from `X-Comporta-User`, then `metadata.user_id`, then `user`. The first one present is used, on every format, and a present but empty value is refused instead of falling through to the next. The header goes no further than the gateway.

**What is accepted:** 1 to 128 characters of `A-Z a-z 0-9 _ . : -`, compared exactly: no trimming and no change of case. IDs shaped like an email address, or a valid CPF or CNPJ (numeric or alphanumeric, with or without the usual mask, check digits verified), are refused. A long ID that merely contains such a number is fine, and an opaque ID that happens to form a valid document is refused too. Only these fields are checked: an ID your app copies into a message or into another metadata field is content, and stays as it is.

| `comporta_code` | Message |
|---|---|
| `user_required` | `this app requires a user ID (X-Comporta-User header)` |
| `user_invalid` | `user ID must be 1-128 characters of [A-Za-z0-9_.:-]` |
| `user_email_not_allowed` | `user ID looks like an email address; send an opaque ID instead` |
| `user_document_not_allowed` | `user ID looks like a CPF or CNPJ; send an opaque ID instead` |

**Without an ID:** an app with `require_user: true` gets `user_required`, read from the configuration in force when the request arrived. Otherwise the request counts as the app's anonymous user, kept apart from a user whose ID is literally `anonymous`. `GET /v1/models` never asks for a user.

**What the provider sees:** a pseudonym of 32 hexadecimal characters, HMAC-SHA256 truncated to 16 bytes, stable across restarts and app key rotation. The same person in two apps gets two different pseudonyms, so renaming an app also breaks that app's continuity. Every known identity field in the body is replaced, including ones that lost the precedence, and the native field is added when missing: `metadata.user_id` on `/v1/messages`, which makes a `metadata` that is not an object a 400, and `user` on `/v1/chat/completions`. `count_tokens` replaces what is present and adds nothing. The raw ID is never logged or stored.

**What this does not prove:** Comporta authenticates the app, not its users. The app decides which ID goes with which person and can send any ID it likes, so a pseudonym is only as trustworthy as the app that sent it.

## The identity key

`serve` loads `hmac.key` from the data directory before opening any port, and creates it on the first run. It holds 32 random bytes and follows the same [file protections](configuration.md#files) as the app keys. A file of any other size or with broader access stops the service: Comporta never repairs or replaces it. There is no configuration for it, and changes to the file only apply after a restart.

**Back it up together with the data directory, and keep it private.** Anyone with the key and a list of candidate IDs can recognize pseudonyms. Replacing or losing the key breaks the continuity of per-user history, because the same user gets a new pseudonym, and there is no migration. To rotate it, stop the service and plan for that break. App keys are independent, so rotating them changes nothing here.

When the key is missing, Comporta inspects logical SQLite history, including WAL, pending admissions, per-user aggregates and limit state, before creating a database or migrating it. Unknown files, unsupported schemas and unreadable history fail closed. Existing user history stops startup with `hmac.key not found but usage data exists; restore the key or start with --reset-user-history`. Restore the key from the same backup as the database whenever possible.

With the service stopped, `serve --reset-user-history` authorizes logical unlinking after a lost key. Pending attempts are recovered first; a transaction removes identifiable details and user totals/state while preserving app totals and app budget state. The reset is idempotent across a crash before publishing the new key. It does not transfer old users into anonymous or change app keys. A valid existing HMAC key is never replaced. Unknown history is still refused. Logical unlinking is not forensic erasure of old database pages, backups or media.
