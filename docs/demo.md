# Demo and fake provider

## Demo

```sh
go build -o comporta ./cmd/comporta
./comporta demo
```

![comporta demo: two minutes of simulated traffic, each protection printed as it happens](assets/demo.gif)

`comporta demo` needs no configuration, no provider key and no network. It starts the gateway on `127.0.0.1:8080` and the panel on `127.0.0.1:8081`, answered by the built-in fake provider on a random loopback port, and prints:

```text
Demo running. Open http://localhost:8081 (token: <64 hex characters>). Simulation: 2 minutes. Ctrl+C to stop.
```

Open the URL and sign in with the token. For two minutes a simulator sends real requests through the proxy for three apps and 40 synthetic users, and prints one line as each protection takes effect:

| Time | What happens | Where to see it |
|---|---|---|
| 0 to 15 s | Every user sends a request | Overview, Apps, Users, Requests, Providers |
| 15 s | One user of `support-demo` passes its limit of 3 requests per minute and is blocked | Requests, outcome `blocked` |
| 25 s | `budget-demo` passes its daily budget; premium calls are downgraded to the economy model | Requests, outcome `downgraded` |
| 40 s | An agent of `agent-demo` repeats the same step with a growing context and is cut | Requests and Events, `loop_cut` |
| 60 to 90 s | The primary model answers 529; requests continue on the fallback model | Requests and Events, `fallback`; Providers |
| 120 s | Traffic stops; the panel stays available until Ctrl+C | Every screen |

Each line is printed only after the result is stored and visible in the panel. If an expected result does not appear within 5 seconds, the demo stops with exit code 1 instead of showing a partial run.

Everything lives in a private temporary directory: the generated configuration, the database, the identity key, three app keys that are never shown and the admin token. Ctrl+C drains requests in flight, stops the gateway and removes the directory, so the token printed is useless once the command ends. The demo fails at once, and removes everything, if port 8080 or 8081 is in use.

The demo takes no flags and refuses `--config`. Cache, alerts, sensitive data detection, cross-provider translation and the distributed mode are not part of it.

The recording is generated, never edited: `task demo-recordings` renders `docs/recordings/demo.tape` with a pinned VHS (it needs ttyd, ffmpeg and ports 8080 and 8081 free), and CI renders the same tape on every change and fails if any line of the script does not appear.

## Fake provider

`comporta fake-provider` imitates both APIs with synthetic, deterministic responses, for tests without keys or cost. It listens on `127.0.0.1:9090` by default. The scenario is chosen when it starts, and no request can change it: `success`, `rate-limit` (429), `overload` (529), `server-error` (500), `bad-request` (400), `header-timeout`, `slow-stream`, `disconnect-midstream`, `stream-error-before-chunk` (an overload error as the first stream event, 529 without streaming), `stream-error-after-chunk` (the same error after one event) and `agent-loop`, which answers every conversation with the same tool call, so a client that keeps sending back the same tool result reproduces an agent loop with growing context. `--model-scenario MODEL=SCENARIO`, repeatable, overrides the scenario for one model, so one fake plays a whole fallback chain: `comporta fake-provider --model-scenario fake-claude=overload` overloads `fake-claude` and answers every other model.

```yaml
providers:
  fake:
    api_format: anthropic
    base_url: http://127.0.0.1:9090
    models: [fake-claude]
pricing:
  fake-claude: {input: 2, output: 6, cache_write: 2.5, cache_read: 0.2}
```
