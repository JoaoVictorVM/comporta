# Fallback routing

`fallback` lists up to four models an app tries, in order, when the model it sent cannot answer. Each attempt is one call: a model is never called twice for the same request, and there is no backoff between attempts.

```yaml
apps:
  bot-discord:
    allowed_models: [claude-sonnet-4-5, claude-haiku-4-5, ollama/qwen2.5]
    fallback: [claude-sonnet-4-5, claude-haiku-4-5]
```

- **Where the chain starts:** after the model actually sent. A request for `claude-sonnet-4-5` continues with `claude-haiku-4-5`. A request for a model outside the chain tries the whole chain after it, so at most five models are sent per request. With `on_limit: downgrade`, the downgraded model is the starting point and the requested one is not tried.
- **What triggers it:** HTTP 429, any 5xx including Anthropic's 529, a connection error or a provider timeout, while nothing has been written to the client. A stream falls back only on an error event the gateway recognizes (rate limit or overload) before its first event reaches the client; once any event was delivered, even a heartbeat or a `message_start` without text, the error is forwarded and no other model is tried. HTTP 400, 401, 403, 404 and 413, refusals inside valid answers, broken or oversized answers, `count_tokens` and every refusal decided by the gateway itself (budgets, rate limits, allowlist, sensitive data, loop guard, pause) never fall back.
- **Formats can mix:** a chain entry in another format than the endpoint is translated, request and answer, as [Cross-provider translation](cross-provider-translation.md) describes. An entry that cannot represent the request, such as any other format when the client sent `anthropic-beta`, is skipped before it is quoted or reserved and recorded as a `translation_skipped` event; it never counts as one of the five sends. `config validate` warns with `fallback_disabled` when no allowed model has an alternative in the chain.
- **Time:** a non-streaming request that can fall back has 120 seconds for all its attempts together, or less when `non_streaming_timeout` is lower, counted from admission. Streams keep the per-attempt header and idle timeouts. When the client leaves, the provider call ends at once and no other model is tried.
- **What the client sees:** the answer of the model that responded, with its own `model` field, and `x-comporta-fallback: claude-sonnet-4-5->claude-haiku-4-5 (529)` listing every admitted transition (`A->B (529); B->C (timeout)`). Causes are `429`, the 5xx status, `connection` or `timeout`; model names are percent-escaped. Headers of failed attempts, `Retry-After` included, never reach the client, and a provider cannot send its own `x-comporta-*` headers.

| `comporta_code` | Status | Cause |
|---|---|---|
| `fallback_exhausted` | 502 | Every eligible model failed: `all fallback models failed (claude-sonnet-4-5: 529, claude-haiku-4-5: timeout)` |
| `fallback_deadline_exceeded` | 504 | The shared deadline ran out, with the causes seen so far |
| `fallback_policy_target_exhausted` | 503 | The next attempt exceeded a budget and `on_limit: downgrade` requires a target that already failed in this request; it is not sent again |
| Limit codes (`budget_exceeded`, `hard_cap_exceeded`, ...) | 429 | The next attempt does not fit a limit; fallback never goes around a protection |
| `usage_storage_unavailable` | 503 | The result of the previous attempt could not be made durable; nothing else is sent |

Without a chain, or without an alternative, the original error is returned unchanged.

**Cost and limits:** every attempt is quoted with its own model's price, reserved before it is sent and settled before the next one is reserved; budgets, hard caps and `on_limit` apply to each attempt as to any call. A failed attempt whose provider reported no complete usage, including 429 and 529, is charged at its reservation, never as free. The request counts once for `requests_per_minute` and keeps its `max_concurrent` slot from the first attempt to the end; tokens per minute count each attempt at its own admission. A configuration reload in the middle of a chain does not change it: the next attempts keep the chain, prices and policy the request was admitted under.

**Records and events:** each attempt has its own record. Later attempts have outcome `fallback`, the model they replaced and the cause; the policy outcome stays separate. Only the attempt that ended the request counts as a request in the daily totals, all of them count as attempts, cost and tokens, and when the gateway answered something else than that attempt's own result (an exhausted chain, a refusal) the record keeps both. Each admitted transition writes one `fallback` event, in the same transaction as the next attempt's reservation, with the app, the request ID, the attempt index, `from_model`, `to_model` and the cause, but no user hash or content. It means the next model was admitted, not that it answered. After a crash, attempts in flight are charged at their reservation and the last one admitted becomes the terminal one; nothing is sent again. `comporta users forget` and retention remove these records with the user's requests and keep the app totals.

[`examples/fallback.yaml`](../examples/fallback.yaml) runs a chain on the fake provider, without real credentials.

## Cross-provider translation

Requests are translated between Anthropic Messages, OpenAI Chat Completions and the conversational subset of the OpenAI Responses API: system prompts, multi-turn history, images, tool definitions, tool calls and results, tool choice, stop reasons, usage and streaming events. An app keeps its SDK and format; a model of another format receives its provider's protocol and the answer comes back in the client's, with `x-comporta-translated` naming the direction (`openai->anthropic`, `anthropic->openai` or `openai-chat->openai-responses`).

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8080/v1", api_key="cmp_...")
response = client.responses.create(model="claude-sonnet-4-5", input="Resuma o relatório.")
print(response.output_text)
```

Usage is settled from the provider's own counters and shown to the client in its format. Features without an equivalent, such as provider betas, server-side Responses state, built-in tools, reasoning or structured output, make a model ineligible for that request: it is skipped before any reservation and a `translation_skipped` event records the closed feature, or the request ends with 502 `no_eligible_fallback_model` when no model remains. Anthropic providers send `anthropic_version` (default `2026-10-21`) with translated requests. [docs/cross-provider-translation.md](cross-provider-translation.md) has the full matrix, the Responses subset, every feature code and the stream error behavior; [`examples/translation.yaml`](../examples/translation.yaml) runs a mixed chain on the fake provider.
