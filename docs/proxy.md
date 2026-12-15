# Proxy and usage metering

The proxy listens on `127.0.0.1:8080` and the admin listener on `127.0.0.1:8081`. They are separate: no admin route exists on the proxy, and no conversation route on the admin listener. Both refuse a `Host` outside `localhost`, `127.0.0.1`, `[::1]` and `listeners.allowed_hosts` with 421, which protects against DNS rebinding. Forwarded headers are never trusted.

| Endpoint | Format | Notes |
|---|---|---|
| `POST /v1/messages` | Anthropic | Normal and streaming |
| `POST /v1/messages/count_tokens` | Anthropic | Advisory count, never treated as consumption |
| `POST /v1/chat/completions` | OpenAI, also used for Ollama | Normal and streaming |
| `POST /v1/responses` | OpenAI Responses API, conversational subset | Normal and streaming, always translated, see [Cross-provider translation](cross-provider-translation.md) |
| `GET /v1/models` | Chosen by the client | Local list, see below |

Every other path or method returns 404 `endpoint not allowed by Comporta`, without forwarding anything, so an app cannot use your provider key for files, batches or admin APIs. The admin listener has only `GET /healthz`, which answers `{"status":"ok"}` and says nothing about providers.

**What reaches the provider:** when the model's provider speaks the route's format, the body exactly as received, byte for byte, including unknown fields, with documented patches. End-user fields are replaced by a pseudonym, as [End users](end-users.md) describes. On OpenAI-format streaming, `stream_options.include_usage` is set to `true` so that usage can be measured, and if the client did not ask for it, the extra usage chunk is removed before delivery. Generation output is capped by the app's `max_tokens`: a higher value is reduced and an absent OpenAI limit is inserted. An existing `max_completion_tokens` field keeps its name, and the cap bounds the admission quote. With `on_limit: downgrade` the `model` field can be replaced, see [Limit policies](limits.md#limit-policies). Only `content-type`, `anthropic-version` and `anthropic-beta` are forwarded; every other client header is dropped, and the app key is replaced by the provider key. The destination comes only from the configuration. Redirects are never followed, proxy environment variables are ignored, and a remote provider name that resolves to a private, loopback or link-local address is refused. A base URL may end in `/v1` or not; the same path results. A model of another format gets the request translated to its provider's protocol, as [Cross-provider translation](cross-provider-translation.md) describes.

**Errors** use the format of the route and carry a `comporta_code`. Provider error messages are never passed on, because they can echo prompts: status and category are preserved and the message is rebuilt. Inside a stream already started, the failure is an error event followed by closing the stream, so a truncated stream never looks like a success.

| `comporta_code` | Status | Meaning |
|---|---|---|
| `endpoint_not_allowed` | 404 | Route or method outside the list |
| `host_not_allowed` | 421 | `Host` not allowed |
| `invalid_request` | 400 | Invalid JSON, types, duplicate keys or query |
| `user_required`, `user_invalid`, `user_email_not_allowed`, `user_document_not_allowed` | 400 | End-user identifier missing or refused, see [End users](end-users.md) |
| `model_unknown`, `provider_format_mismatch` | 400 | Model not declared, or declared in another API format on `count_tokens` or as a downgrade target |
| `model_not_allowed` | 403 | Model outside the app's `allowed_models` |
| `price_unknown`, `pricing_overflow` | 400 | No effective price, or cost outside the supported integer range |
| `rate_limited`, `concurrency_exceeded`, `budget_exceeded`, `budget_reserved`, `hard_cap_exceeded` | 429 | A limit or budget, see [Limits and budgets](limits.md#limits-and-budgets) |
| `limits_unavailable` | 503 | Limit state cannot be verified under `fail_closed` |
| `usage_storage_unavailable` | 503 | No accounting capacity, or durable admission could not be confirmed; provider is not called |
| `unsupported_media_type` | 415 | Body is not uncompressed JSON |
| `request_too_large` | 413 | Body over `max_body_bytes` |
| `provider_unreachable`, `provider_redirect`, `invalid_upstream_response` | 502 | Provider could not be used |
| `provider_timeout` | 504 | A deadline expired |
| `provider_rate_limited`, `provider_overloaded`, `provider_error` | Provider's | Provider refused or failed |
| `no_eligible_fallback_model` | 502 | No model of the request's chain can represent it in its protocol, see [Cross-provider translation](cross-provider-translation.md) |
| `response_translation_failed` | 502 | A provider answer could not be converted to the client's format |
| `internal_error` | 500 | A panic, limited to that request and logged without content |

**Limits:** request body 10 MB, response headers from the provider 60 s, non-streaming requests 300 s in total including reading the body, stream silence 60 s, all configurable under `listeners`. Fixed: 64 MB per non-streaming response, 10 MB per stream event, JSON nesting of 128 levels, 64 KiB of request headers. On shutdown, requests get 10 s to finish and are then canceled, so a long stream can end when the service stops.

**Duplicate JSON keys are refused** anywhere in the body, because the gateway and the provider could otherwise read different values. Each client connection carries one request, which is what lets a reload change the header timeout, so clients open a new connection per request. Timeouts and allowed hosts apply to new requests after a reload; requests in flight keep the configuration and identity they started with. Connections to providers use HTTP/1.1.

## Model catalog

`GET /v1/models` lists the app's `allowed_models` in the format of the client, without calling a provider, so it costs nothing and says nothing about availability. `created` and `created_at` hold fixed values because the configuration has no release dates. The Anthropic format supports `limit`, `after_id` and `before_id`. Calls are held to the same list: any other model gets 403 `model_not_allowed`.

## Usage and privacy

Each provider call produces a private SQLite record with counters, timing, categories and the user's app-scoped pseudonym, never content, raw user identifiers, request digests or raw errors. A counter the provider did not report stays unknown. Observed counters are preserved even when the final cost must use a conservative estimate. `count_tokens` has its own operation and advisory counter, with zero generation cost and zero consumption tokens. Listing models is free and creates no consumption.

Prompts and responses stay in memory for the duration of the request and are not logged, and no option enables logging them. A privacy test sends marked prompts and identifiers through the gateway, including error paths, and fails if a marker appears in logs, answers built by the gateway, results, database artifacts or generated files. It requires nonempty persisted usage, aggregates and events and scans the DB/WAL before and after recovery. [`tests/privacy/coverage.json`](../tests/privacy/coverage.json) tracks these channels, including the metrics, the traces and the bodies delivered to alert receivers.

## Prices and estimated cost

Money is represented as integer microdollars. Token rates are integer microdollars per million tokens. The exact products of input, output, cache write and cache read are added before rounding up once per attempt. OpenAI cached input is excluded from regular input; reasoning tokens already included in output are not charged again. Anthropic cache writes preserve their 5-minute and 1-hour breakdown. If only the write total is known, the highest applicable write rate is used. Reviewed long-context tiers apply to the entire request, including cached input when selecting the tier.

`pricing` YAML entries replace a model's whole embedded entry, including tiers. Only exact reviewed model IDs are recognized. An OpenAI-compatible local/private provider with no override and no embedded entry is treated as free; a private address alone does not make an Anthropic-format provider free. Configure an explicit override for a paid local proxy. An unpriced generation returns 400 `no price defined for model "x"; add it under pricing in comporta.yaml` before forwarding.

```sh
comporta pricing check
COMPORTA_ADMIN_TOKEN=... comporta usage --app my-app --since 7d --config comporta.yaml
```

The price catalog is dated and never refreshed over the network at runtime. `pricing check` warns when its age exceeds 60 days; update the binary or supply YAML overrides. All monetary output is **estimated cost**, not an invoice. Taxes, negotiated discounts, regional modifiers and extra paid tools are not represented by the four token dimensions.

Admission estimates input as `ceil(max(original_body_bytes, effective_body_bytes)/3) + 1600*image_count`. This heuristic is tested against the synthetic fixture corpus, not a universal tokenizer guarantee. The quote freezes rates, source, catalog date, configuration generation, output cap and the app's timezone. Its input-only price is distinct from its conservative reservation, which includes capped output and the highest applicable input/cache/tier rates. Real usage above the quote is retained and marked, never truncated. Partial or missing usage settles at the greater of known cost and the frozen conservative quote.

## Durable usage and retention

`data_dir/usage.sqlite` uses SQLite without CGO, versioned transactional migrations, WAL and `synchronous=FULL`. An exclusive `usage.lock` protects the directory from another service or offline reset. DB/WAL/SHM and the directory must be private. Use a local filesystem with working locks and sync; network volumes and replicas sharing this store are unsupported.

Every attempt is admitted durably before contacting the provider. There are 50,000 pending slots, including active attempts and completions awaiting commit. A full queue or failed admission write returns 503 without forwarding. Completed results are journaled and materialized in batches of at most 1,000, every two seconds or when a batch fills. Records, app/user daily totals, completion events and journal removal share one transaction. Failed writes retain the batch and its slots, with bounded retry and sanitized diagnostics. These slots reserve accounting capacity, not budget money.

After a crash, a completed journal entry preserves its exact reported result. An admission without a durable result produces a conservative recovered record, without repeating the provider call. This can account for an attempt that crashed before sending; it cannot reconstruct provider usage that never reached durable storage. Shutdown drains handlers, flushes and checkpoints with a ten-second accounting deadline; failure returns an error and leaves the journal recoverable. These guarantees rely on the filesystem honoring sync and locks and do not cover physical disk loss.

```yaml
storage:
  retention_days: 30  # 1 through 365; reload affects future maintenance
```

Hourly maintenance removes expired request/event/configuration details in batches, preserves pending journal entries, and never re-adds their totals. Daily aggregates are retained indefinitely, with the original civil day and timezone. `usage` queries the running gateway (see [Operations](operations.md#usage)): app totals and user totals are never added together, `--since 7d` includes today and the previous six civil days, and totals are an exact six-decimal USD amount. Finalizations may take two seconds to appear. Removed apps remain queryable using their historical timezones. Internal typed events have a durable history and a bounded live bus; slow consumers must resynchronize after overflow. Administrative APIs, policies, the panel, alerts and telemetry remain separate consumers.
