# Operations

The admin API lives only on the admin listener (`127.0.0.1:8081` by default), under `/admin/v1`. It does not exist on the proxy port.

## Admin token

On the first start `serve` creates a 32-byte random token and prints it once on stdout: store it then. The data directory keeps only its SHA-256 in `admin-token.json`, with the same private permissions as the other files, and a restart never prints it again. While running, the gateway holds `admin-token.lock`.

If the token is lost, stop the gateway and run `comporta admin reset-token --config comporta.yaml`: it prints a new token once and keeps pauses, usage and the user identity key. It refuses while the gateway runs. A token file that disappears or is corrupted after the first start stops the gateway at startup until a reset; it is never replaced silently.

CLI commands send the token as `Authorization: Bearer`, from `--token` or `COMPORTA_ADMIN_TOKEN` (the flag wins). The destination is the admin listener of `--config` (a wildcard bind is reached on `127.0.0.1`) or `--admin-url`. Plain HTTP is accepted only for a loopback address; a remote gateway needs HTTPS with standard certificate validation. Redirects and proxy environment variables are ignored. A missing or wrong token answers 401 `invalid admin token`; the tenth failure from one address within 60 seconds blocks that address for 5 minutes, with 429 and `Retry-After`, even for a valid token.

## Pause and resume

```sh
$ comporta pause bot-discord
bot-discord paused at 03:12:44; resume with: comporta resume bot-discord
```

When the command returns, every new request of the app is refused with 503 `app bot-discord is paused by an operator` (`comporta_code: app_paused`), in the SDK error format and without contacting the provider. Requests already admitted, streams included, finish normally. `GET /v1/models` keeps answering. A pause consumes no budget.

`pause --all` pauses every app, including apps added later by a reload. `resume --all` clears the global pause and every individual one. Resuming one app while the global pause is on says that the app remains paused. Pauses are stored in `runtime_state`, survive restarts and reloads, and are the one documented exception to "YAML is the source of truth". The pause of a removed app stays stored and can be cleared with `resume`. Each change writes a `paused` event with `paused: true` or `false`.

## Deleting an end user

```sh
$ comporta users forget user_42
deleted 16 rows; unlinked 4 rows kept for app totals; cleared 2 in-memory counters
```

The ID is pseudonymized for every app with any state, including apps removed from the YAML, and is never stored or logged by the gateway (it stays in your shell history). New requests of that user get 503 `user_maintenance` for the duration; requests already running are given up to 10 seconds to finish and reach accounting, otherwise the command fails with 409 and deletes nothing. Then one transaction deletes the user's request records, daily totals, events, user budgets and reservation items, and unlinks the user from reservations, rate events, the limit ledger and the checkpoint. The response cache of every app involved is emptied as well. App totals, app budgets and app rate limits do not change. A locked database is retried for 10 seconds; after that the answer is `deletion failed; no records were removed`. A user without records gets `no records found for this user ID` with exit code 0. `anonymous` names a user called anonymous, never the anonymous bucket.

Deletion is logical: it does not overwrite old SQLite pages, backups or disks. It does not ban the user: new traffic creates new history. If the connection drops after the request was sent, the CLI reports an unknown outcome; the command is safe to repeat.

## Usage

`comporta usage` needs the running gateway and the token: it no longer reads the database directly. Without `--app` it covers every app, including removed ones. `--user` and `--anonymous` select only that user's rows and are mutually exclusive; without them the app totals are shown. `--since Nd` (default `7d`) counts civil days back from now in each app's timezone, or the historical timezone of a removed app. `--from` and `--through` select recorded day labels, inclusive. A period covers at most 366 days. `--json` prints the full result.

## Admin API

Requests and answers are JSON (at most 16 KiB, `Content-Type: application/json`, unknown fields rejected). Answers carry `Cache-Control: no-store`. Failures use `{"error":{"code":"...","message":"..."}}`.

| Route | Body | Answer |
|---|---|---|
| `POST /admin/v1/session` | `{"token":"..."}` | 201 and an `HttpOnly`, `SameSite=Strict` session cookie for 12 hours |
| `DELETE /admin/v1/session` | none | 204, session ended |
| `GET /admin/v1/pause` | none | global state and the stored pauses |
| `POST /admin/v1/pause`, `POST /admin/v1/resume` | `{"app":"x"}` or `{"all":true}` | effective state |
| `POST /admin/v1/users/forget` | `{"user_id":"..."}` | row counts, without the ID |
| `POST /admin/v1/usage/query` | `app`, `user_id` or `anonymous`, `since` or `from`+`through`, `limit`, `cursor` | rows, totals of the whole filter and `next_cursor` |

Requests authenticated with the session cookie must send a matching `Origin` on every POST and DELETE. IDs never go in a URL. Counts and money in usage answers are decimal strings. Usage cursors are signed with a per-process key and stop working after a restart. Sessions live in memory and end on restart.

The [admin panel](admin-panel.md) logs in through the same credential, sessions and address guard as these routes.
