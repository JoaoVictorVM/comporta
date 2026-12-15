# Response cache

The response cache answers a repeated deterministic request from memory, without calling the provider. It is off by default and enabled per app.

```yaml
cache:
  max_bytes: 256000000          # default and maximum, decimal bytes, shared by every app
apps:
  support:
    cache:
      enabled: true
      ttl_seconds: 600          # 1 to 3600, default 600
      shared_across_users: false
```

- **What is cached:** only `POST /v1/messages` and `POST /v1/chat/completions` with `temperature` present and equal to zero. Absent, `null` or any other value is never cached. `0` and `0.0` are both zero, but they are different requests.
- **Exact match:** an entry is reused only for the same app, the same end user (or the anonymous bucket of the app), the same provider, model, route and stream flag, the same protocol headers such as `anthropic-version`, and the same body bytes after the gateway's own changes. Field order, whitespace, unknown fields, tools, images and `stream_options` all count: reordering a JSON object is a miss. There is no semantic matching.
- **What is replayed:** the successful answer exactly as the client first received it, with status 200, its content type and `x-comporta-cache: hit`. A stream is replayed event by event in its original order, terminal included (`[DONE]` or `message_stop`), and the SDK reads it as a normal stream. The usage chunk is only present when the client asked for it. Only an answer that finished with a confirmed terminal, complete usage and no error, and whose record was made durable, is stored; errors, cut streams and answers from a later model of a fallback chain never are. Miss and bypass add no header.
- **Usage shown versus usage charged:** the replayed body keeps its original ids, timestamps and `usage`, so SDKs keep working. That usage belongs to the call that filled the cache. The hit itself consumes nothing: it is recorded with outcome `cached`, cost 0 and zero tokens, its reservation is released, and a `cached` event is written next to `request_completed`. `cache_read_tokens` and `cache_write_tokens` still mean the provider's own prompt caching.
- **Protections still apply:** the cache is read after authentication, pauses, deletion barriers, sensitive data inspection, the loop guard, the limit policy and the reservation. A hit counts for `requests_per_minute` and the loop guard and holds its `max_concurrent` slot until the replay ends. A budget or hard cap that cannot reserve the request refuses it even when the answer is cached: the cache never goes around a limit. With `on_limit: downgrade` the answer is stored under the model actually sent, and the response headers come from the current request.
- **Sensitive data:** a request whose content was redacted is never read from nor stored in the cache, with or without `rehydrate`, and neither is one whose inspection could not finish. `detect` alone, or a `redact` rule that found nothing, does not prevent caching.
- **`shared_across_users`:** lets any user of the same app receive an entry filled by another user, never across apps. The identity fields the gateway writes are left out of the match, but the answer itself may have been influenced by the first user, by their content or by a provider that echoes the user field. Enable it only for outputs that are not personal.
- **Memory:** one LRU across all apps, bounded by `max_bytes`. The budget counts the stored bytes, the captures in progress, replays still reading an evicted entry and a fixed overhead per entry and event; it is not a limit on the process memory. A single answer above 16 MB, or one that does not fit the free budget, is still delivered but not kept. Concurrent misses of the same request each call the provider.
- **Expiry and invalidation:** the TTL starts when the answer is stored, and a hit never extends it. Any applied reload empties the cache, whatever changed; a rejected or unchanged reload keeps it. Lowering `max_bytes` evicts at once what is not being replayed. `comporta users forget` empties every app the user had state in, shared entries included, and a capture that started before it is discarded.
- **Restart:** the cache lives in memory only. Nothing is written to the data directory, logs, events or the database, and every start begins empty.

**Hit rate:** for an app and a period, the number of generation requests recorded with outcome `cached` divided by all generation requests recorded, counting each request once (the terminal attempt, plus refusals before admission). It describes the real traffic in the retained records and is not an estimate of money saved.

[`examples/response-cache.yaml`](../examples/response-cache.yaml) shows default isolation and a shared app on the fake provider, without real credentials.
