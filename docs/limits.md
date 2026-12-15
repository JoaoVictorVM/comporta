# Limits, budgets and policies

## Limits and budgets

Per-minute limits, concurrency limits and calendar budgets apply to every app and, identically, to each of its end users. The anonymous bucket of an app is separate from identified users and from every other app.

```yaml
apps:
  bot-discord:
    timezone: America/Sao_Paulo   # defaults to the root timezone
    fail_mode: fail_closed        # or fail_open; defaults to the root fail_mode
    limits: {requests_per_minute: 600, tokens_per_minute: 200000, max_concurrent: 20}
    budget: {usd_per_day: 2.00, usd_per_month: 40.00, tokens_per_day: 2000000}
    hard_cap: {usd_per_day: 2.40}
    per_user:
      limits: {requests_per_minute: 10, max_concurrent: 4}
      budget: {usd_per_day: 0.20}
```

- **Sliding windows:** `requests_per_minute` and `tokens_per_minute` count admissions in the last 60 seconds of monotonic time, so with a limit of 60 the 61st call within any 60 second span is refused, across civil minute boundaries. A call exactly 60 seconds later no longer competes. Refused calls consume nothing.
- **Concurrency:** `max_concurrent` defaults to 20 per app and 4 per user and lasts until the attempt ends, including the whole stream.
- **Budgets:** daily budgets renew at 00:00 and monthly budgets on day 1 in the timezone of the app, using calendar rules (days of 23 or 25 hours, month ends, leap days), never fixed durations. Token budgets and `tokens_per_minute` count the four disjoint usage dimensions: input, output, cache write and cache read.
- **Reserve and settle:** before forwarding, the worst case (the cost of the frozen quote, and estimated input plus capped output in tokens) is reserved against every applicable dimension of the app and the user, atomically: one refusal changes nothing. After the response the reservation is replaced by the real cost. A cancellation or error settles what was consumed; when usage is incomplete, each dimension is charged the greater of what was observed and what was reserved. An attempt that was never sent releases its money and tokens but still counts as a request.
- **`count_tokens`** counts toward requests per minute and concurrency only. `GET /v1/models` counts toward nothing.
- **Order:** limits are evaluated as request rate, token rate, concurrency, hard caps, then budgets, app before user, and within budgets USD per day, USD per month, tokens per day, tokens per month. The first exceeded limit names the refusal. Hard caps use the same balances as budgets with their own ceilings.
- **Policies:** `on_limit` can downgrade or warn instead of blocking a budget, never a rate or concurrency limit; see [Limit policies](#limit-policies).

Refusals use the error envelope of each SDK, with HTTP 429 and `rate_limit_error`, plus `limit_name` (the configuration path), `scope` (`app` or `user`), `reason` and, when known, `renews_at` (UTC, RFC 3339):

| `comporta_code` | Cause |
|---|---|
| `rate_limited` | Request or token rate. `Retry-After` gives whole seconds when the release time is known; tokens still held by calls in flight have no known release time, so no promise is made |
| `concurrency_exceeded` | `too many concurrent requests for this user (limit 4)`, or the app variant; no `Retry-After` |
| `budget_exceeded` | Spent budget: the call does not fit even without other reservations, `reason: spent` |
| `budget_reserved` | The call would fit once calls in flight settle, `reason: reservation`, recorded apart from spent-budget blocks |
| `hard_cap_exceeded` | A hard cap, with `reason` spent or reservation |
| `limits_unavailable` | 503, `limits cannot be verified; request rejected (fail_closed)` |

```text
daily budget of $2.00 for app bot-discord would be exceeded (spent $1.97, reserved $0.00); renews at 00:00 America/Sao_Paulo (in 3h12m)
```

Every refusal before an attempt is stored as a blocked record with attempt 0, zero cost and its reason, plus a `blocked` event; it never enters the daily totals.

**Headers:** admitted calls carry `x-comporta-budget-remaining` (USD with six decimals, or tokens), `x-comporta-budget-reset` (Unix seconds), `x-comporta-budget-unit` (`usd` or `tokens`) and `x-comporta-budget-limit` (the configuration path, which tells a hard cap from a budget) for the applicable budget with the smallest fraction left after the reservation, compared exactly. They are sent with the status line, before the first stream event, and describe the moment of admission, not the balance when a stream ends. They are absent without an applicable budget or while limit state is degraded. Provider headers with the `x-comporta-` prefix are dropped.

**Durability:** the reservation is written in the same transaction as the usage journal entry, and the settlement in the same transaction as the result, before anything is forwarded or released in memory. Counters live in memory, a checkpoint is written every 5 seconds and at shutdown, and the ledger after the last checkpoint is replayed at startup. After a crash, reservations of calls in flight are settled from their recorded result or, without one, at their reserved value, and nothing is sent again. Recovery happens before the listeners open and can be repeated after another crash. On the first start over an existing usage database, budgets are seeded once from the daily totals, counting a day only partly inside the current window in full; token history that cannot be proven blocks that token budget until its next boundary instead of reading as zero.

**Clock and reload:** a wall clock that moves back more than 5 seconds logs a warning, at most one every 30 seconds; windows keep monotonic time and a closed budget window is never reopened, including after a restart with an earlier clock. A new ceiling applies to new admissions and keeps what was spent and reserved; removing a limit and adding it back keeps the history. A call that started under an older configuration generation than one the coordinator already applied is admitted again under the current one. A new timezone takes effect when the active windows of the configured budgets end, and the window then in force starts with the spending of the old windows it overlaps; the limit state reports the active and pending timezone.

**Fail modes:** with `fail_closed`, the default, a call is refused with 503 when limit state cannot be read or written, for example when a checkpoint fails or a failed settlement also fails its retry. With `fail_open` the call proceeds, its record is marked degraded, limits are still evaluated from memory, and a `limit_state_unavailable` event (severity warning, per app) and a log warning are emitted; `limit_state_recovered` follows once state is persisted again. `fail_open` never bypasses the usage journal: if usage cannot be admitted durably the call gets 503 `usage_storage_unavailable`. Arithmetic overflow and integrity failures never fail open. For apps in `fail_open`, the per-app event is also delivered as an alert, see [Alerts](alerts.md).

**Guarantee and its limits:** admissions are serialized with their reservations, so when real usage stays within the reservation, concurrent calls cannot overrun a budget. A test fires 500 simultaneous calls at one budget in 100 consecutive rounds against SQLite and the fake provider and checks that spend never exceeds the budget by more than the largest single reservation; on the reference Windows machine every round stayed within the budget. When a provider reports more usage than estimated, the real cost is charged and the budget then refuses new calls, but several calls in flight that all exceed their estimate can together exceed the budget by more than one reservation; a test demonstrates this case. `fail_open` also suspends the guarantee while degraded. Token estimation is a heuristic, not a tokenizer.

**Measured cost:** admission and settlement reuse the two synchronous `synchronous=FULL` commits that metering already made, now carrying the reservation. On the reference Windows machine, sequential non-streaming calls through the fake provider measured a p95 of 6.7 ms against 2.0 ms without metering and limits, and streaming time to first byte a p95 of 3.6 ms against 2.6 ms. The coordinator alone takes about 27 µs per reserve and settle. The sustained load target of 200 requests per second for 5 minutes is measured by the performance workflow, see [Benchmarks](benchmarks.md).

**Deleting a user:** `comporta users forget` removes a user's limit state together with the user's records, see [Operations](operations.md#deleting-an-end-user).

## Limit policies

`on_limit` chooses what happens when a calendar budget is exceeded. Rate, token rate and concurrency limits always block, whatever the policy: they protect capacity, not money.

```yaml
apps:
  bot-discord:
    allowed_models: [claude-sonnet-4-6, claude-haiku-4-5]
    max_tokens: 4096                 # default; larger values are lowered
    on_limit: downgrade              # block (default), downgrade or warn
    downgrade_to: claude-haiku-4-5
    budget: {usd_per_day: 2.00}
    hard_cap: {usd_per_day: 2.40}    # 120% of the budget by default with downgrade
```

- **`block`** answers 429 `budget_exceeded` with `limit_name`, `scope`, `reason` and `renews_at`, as [Limits and budgets](#limits-and-budgets) describes. A budget committed only by calls in flight still answers `budget_reserved`.
- **`downgrade`** sends `downgrade_to` instead of the requested model once a budget is exceeded, and continues while spend stays below the hard cap. Only the `model` field of the body changes, together with the documented output cap and identity patches; unknown fields and the content already sanitized by [sensitive data detection](sensitive-data.md) are kept. The target is priced on its own body, reserved and settled at its own price, and the answer carries `x-comporta-downgraded-from: <requested model>` with the status line, before the first stream event. The `model` field of the response is the one the provider returned; it is never rewritten. A request that already names the target is admitted as downgraded without the header. A target in another API format than the endpoint is refused with 400 `provider_format_mismatch` without calling any provider; `config validate` warns about such apps. If the target provider cannot be reached the answer is 502 and the original model is never tried instead.
- **`warn`** forwards the request unchanged, records it as `warned` and emits a durable `warned` event at admission. **Without `hard_cap`, warn has no financial ceiling**: spend can grow past the budget until the window renews. Capacity limits still apply.
- **Hard cap:** once spent plus reserved reaches the hard cap, every new generation of the app or user is refused with 429 `hard_cap_exceeded` under every policy, even one that would cost nothing, until the window renews: `daily hard cap of $2.40 for app site-suporte would be exceeded (spent $2.40, reserved $0.00); renews at 00:00 America/Sao_Paulo (in 3h12m)`. A request whose projection lands exactly on the cap is still admitted. With `downgrade`, the cap is checked against the target that is actually sent, so a cheaper target can fit where the original would not. A hard cap alone, without an exceeded budget, never triggers a downgrade.
- **Allowed models:** a request for a model outside `allowed_models` gets 403 `model "claude-opus-x" is not allowed for app bot-discord` before anything is reserved or sent, also on `count_tokens`. A downgrade never turns a forbidden model into an allowed one.
- **Output cap:** generation output is capped by `max_tokens`; a higher value is lowered, and an OpenAI request without an output limit gets it inserted. The cap applies to both the requested model and the target.
- **Unknown state:** a budget whose history cannot be proven is never relaxed by `warn` or `downgrade`. With `fail_mode: fail_open`, calls proceed from memory while limit state is unavailable, so the hard cap is not a guarantee during that time.

**Safety trade-off:** downgrade and fallback send the conversation to a different model, which can behave differently on safety, refusals and quality. Configuring `downgrade_to` or `fallback` means accepting that trade-off for the app. A lower price is never inferred from the model name: compare the prices of both models, and rely on the hard cap as the financial bound.

Every admission decided by a policy keeps the decision with its record: `PolicyOutcome` (`blocked`, `warned` or `downgraded`), the limit, scope, reason and renewal that triggered it, and the requested and used models, apart from the transport result, so a warned call that later failed upstream still shows its error. `warned` and `downgraded` events are written in the same transaction as the reservation, carry the request ID, app, limit and models but no user hash or content, and are removed by `comporta users forget` with the user's requests. A configuration reload that overtakes an admission prepares the request again on the new configuration (allowlist, output cap, sanitization, target and price) under the same request ID, at most three times before answering 503; a call already admitted keeps its model, body and price, and a stream in flight finishes even if the new cap is lower.

[`examples/limit-policies.yaml`](../examples/limit-policies.yaml) shows the three modes on the fake provider, without real credentials.
