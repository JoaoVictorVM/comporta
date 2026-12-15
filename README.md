<h1 align="center">Comporta</h1>

<p align="center">
  <strong>A self-hosted LLM gateway that keeps AI spend, agents and personal data under control.</strong>
</p>

<p align="center">
  <a href="https://github.com/JoaoVictorVM/comporta/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/JoaoVictorVM/comporta/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/JoaoVictorVM/comporta/actions/workflows/security.yml"><img alt="Security" src="https://github.com/JoaoVictorVM/comporta/actions/workflows/security.yml/badge.svg"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/JoaoVictorVM/comporta"><img alt="OpenSSF Scorecard" src="https://api.scorecard.dev/projects/github.com/JoaoVictorVM/comporta/badge"></a>
  <a href="docs/release-verification.md"><img alt="Releases signed with Sigstore" src="https://img.shields.io/badge/releases-signed%20with%20Sigstore-2e7d32"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/JoaoVictorVM/comporta"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <strong>English</strong> | <a href="README.pt-BR.md">Português</a>
</p>

Comporta sits between your applications and the LLM providers they call. Apps keep the official Anthropic or OpenAI SDK and change only the base URL and the key. In exchange, every call goes through budgets that hold under concurrency, a loop guard for runaway agents, detection and redaction of personal data, fallback across providers and an audit trail that never stores prompts.

![comporta demo: two minutes of simulated traffic, each protection printed as it happens](docs/assets/demo.gif)

The recording is generated from [`docs/recordings/demo.tape`](docs/recordings/demo.tape) by `task demo-recordings`, never edited by hand. CI renders it again on every change.

## Why Comporta

Putting an LLM in production raises the same questions in every team:

- **Spend:** one bug or one heavy user can consume a month of budget in an afternoon, and many budget checks overshoot when calls run in parallel.
- **Agents:** an agent stuck repeating the same tool call burns money until someone notices.
- **Personal data:** prompts carry CPFs, cards, email addresses and API keys that should never reach a third party, let alone a log.
- **Availability:** a provider that answers 429 or 529 takes your feature down with it.

Comporta answers them in one static Go binary, with SQLite by default and no external service required.

## Features

**Spend control**
- Per-app and per-user limits: requests and tokens per minute, concurrency, daily and monthly budgets in USD or tokens, in each app's timezone.
- Worst-case reservation before each call, so concurrent requests cannot overrun a budget by more than one reservation. Tested with 500 simultaneous calls, 100 times.
- Policies when a budget runs out: block, downgrade to a cheaper model or warn, always bounded by a hard cap.
- Allowed models and output caps per app, and an exact-match response cache that answers repeated deterministic requests at no cost.

**Protection**
- Loop guard that cuts an end user whose traffic looks like an agent loop, before anything reaches the provider.
- Sensitive data detection for CPF, CNPJ, payment cards, email addresses, Brazilian phone numbers, PIX keys and secrets, with count, redact (and restore in the answer) or block per category.
- End users identified only by an app-scoped HMAC pseudonym. Prompts and responses are never stored or logged, and a privacy test fails the build if they are.

**Routing**
- Fallback chains of up to five models on 429, 5xx, timeouts and connection errors.
- Translation between Anthropic Messages, OpenAI Chat Completions and the OpenAI Responses API, so one chain can mix Anthropic, OpenAI and Ollama models.

**Operations**
- Hot reload of the YAML configuration, with invalid edits rejected as a whole.
- App keys stored only as hashes, with rotation and revocation without restart.
- Read-only admin panel with live updates, an admin API and CLI commands to pause apps, delete a user's records and query usage.
- Alerts to signed webhooks, Discord, Slack and ntfy; Prometheus metrics and OpenTelemetry traces.
- Multiple replicas sharing budgets and limits through Postgres and Redis, with an official Helm chart.

**Supply chain**
- Releases signed with Cosign keyless, with SPDX SBOMs and SLSA provenance.
- A threat model in which every threat links to the tests that cover it, checked by CI.

## How it works

```mermaid
flowchart LR
    apps["Your apps<br/>(Anthropic or OpenAI SDK)"] -->|app key| proxy
    subgraph comporta["Comporta"]
        proxy["Proxy :8080"] --> checks["Auth, pause, user ID<br/>sensitive data, loop guard"]
        checks --> limits["Limits, policies<br/>and reservation"]
        limits --> cache{"Response cache"}
        cache -->|miss| router["Fallback and<br/>translation"]
        router --> meter["Metering<br/>(no content)"]
        admin["Admin :8081<br/>panel, API, metrics"]
    end
    router -->|provider key| providers["Anthropic, OpenAI,<br/>Ollama"]
    meter --> store[("SQLite, or<br/>Postgres + Redis")]
    admin --> store
```

The proxy and the admin listener are separate: no admin route exists on the proxy port and no conversation route on the admin port. Every refusal decided by the gateway happens before the provider is called, and every call is accounted for durably before it is sent.

## Quick start

### Try the demo

The demo needs no configuration, no provider key and no network:

```sh
go install github.com/JoaoVictorVM/comporta/cmd/comporta@latest
comporta demo
```

It starts the gateway, the admin panel on `http://localhost:8081` and a built-in fake provider, then sends two minutes of simulated traffic that triggers each protection. See [Demo and fake provider](docs/demo.md).

### Run it with your provider

Building from source needs Go at the version in [`go.mod`](go.mod). Signed binaries for Linux, macOS and Windows and a container image are published on the [releases page](https://github.com/JoaoVictorVM/comporta/releases).

```sh
go build -o comporta ./cmd/comporta
cp examples/comporta.yaml comporta.yaml
echo 'ANTHROPIC_API_KEY=your-key' > .env
./comporta keys create my-app      # prints the app key once
./comporta serve                   # prints the admin token on the first start
```

Point an existing SDK at the gateway. Nothing else in the application changes:

```python
client = anthropic.Anthropic(base_url="http://localhost:8080", api_key="cmp_...")
client = openai.OpenAI(base_url="http://localhost:8080/v1", api_key="cmp_...")
```

To attribute calls to the people using your app, and enable per-user limits, add one header with an opaque ID:

```python
client = openai.OpenAI(base_url="http://localhost:8080/v1", api_key="cmp_...", default_headers={"X-Comporta-User": user.id})
```

### Other ways to run it

- **Docker Compose:** [`compose.yaml`](compose.yaml) runs the distroless image with a read-only filesystem and both ports bound to `127.0.0.1`. See [Deployment](docs/deployment.md#container).
- **Kubernetes:** the Helm chart in [`deploy/helm`](deploy/helm) runs two or more replicas with Postgres and Redis. See [Multiple replicas](docs/multi-instance.md).
- **Observability stack:** `docker compose --profile observability up` adds Prometheus, Grafana with the Comporta dashboard and Jaeger. See [Observability](docs/observability.md).

## Configuration

One YAML file describes providers, models, prices and apps. Secrets are never written in it: they come from the environment, a `.env` file or secret files.

```yaml
timezone: America/Sao_Paulo

providers:
  anthropic:
    api_format: anthropic
    base_url: https://api.anthropic.com
    api_key: ${ANTHROPIC_API_KEY}
    models: [claude-sonnet-4-6, claude-haiku-4-5]

apps:
  support-bot:
    allowed_models: [claude-sonnet-4-6, claude-haiku-4-5]
    budget: {usd_per_day: 5.00, usd_per_month: 100.00}
    on_limit: downgrade
    downgrade_to: claude-haiku-4-5
    per_user:
      limits: {requests_per_minute: 10}
      budget: {usd_per_day: 0.50}
    detection:
      cpf: redact
      card: redact
      secret: block
```

[`examples/comporta.yaml`](examples/comporta.yaml) is the minimal file and [`examples/comporta-full.yaml`](examples/comporta-full.yaml) shows every field. The JSON Schema in [`schema/comporta.schema.json`](schema/comporta.schema.json) gives editors autocomplete and validation. `comporta config validate` checks a file in CI without needing any secret.

## Commands

```sh
comporta config validate [path]                    # structure and references, no secrets needed
comporta config validate [path] --resolve-secrets  # also reads the environment, .env and secret files
comporta keys create <app> [--config path]         # creates a key and prints it once
comporta keys rotate <app> [--config path]         # adds a key, keeping the others valid
comporta keys list [--config path]                 # lists keys without revealing them
comporta keys revoke <key-id> [--config path]      # revokes a key
comporta serve [--config path]                     # runs the proxy and admin listeners until interrupted
comporta demo                                      # self-contained demo: gateway, panel and simulated traffic
comporta fake-provider [--scenario name]           # local imitation of both provider APIs
comporta pause <app> | --all                       # stops new requests until resumed
comporta resume <app> | --all                      # restores traffic
comporta users forget <user-id>                    # deletes every record of an end user
comporta usage [--app a] [--user id] [--since 7d] [--json]
comporta pricing check                             # warns when the price catalog is old
comporta admin reset-token                         # new admin token, gateway stopped
comporta storage migrate                           # prepares Postgres for multiple replicas
```

`pause`, `resume`, `users forget` and `usage` talk to the running gateway through the admin API and need the admin token in `COMPORTA_ADMIN_TOKEN` or `--token`. See [Operations](docs/operations.md).

## Documentation

| Topic | Page |
|---|---|
| File format, secrets, hot reload and app keys | [Configuration](docs/configuration.md) |
| Endpoints, error codes, metering, prices and retention | [Proxy and usage metering](docs/proxy.md) |
| Rate limits, budgets, hard caps and `on_limit` policies | [Limits, budgets and policies](docs/limits.md) |
| Fallback chains | [Fallback routing](docs/fallback.md) |
| Anthropic, Chat Completions and Responses translation | [Cross-provider translation](docs/cross-provider-translation.md) |
| Exact-match cache | [Response cache](docs/response-cache.md) |
| Cutting runaway agents | [Loop guard](docs/loop-guard.md) |
| Personal data and secrets in prompts | [Sensitive data detection](docs/sensitive-data.md) |
| User IDs, pseudonyms and the identity key | [End users](docs/end-users.md) |
| Admin token, pause, user deletion, usage and admin API | [Operations](docs/operations.md) |
| Screens and what the numbers mean | [Admin panel](docs/admin-panel.md) |
| Triggers, channels and signed webhooks | [Alerts](docs/alerts.md) |
| Metrics, traces and the Grafana dashboard | [Observability](docs/observability.md) |
| Container and replicas | [Deployment](docs/deployment.md) |
| Postgres, Redis and Kubernetes | [Multiple replicas](docs/multi-instance.md) |
| Demo and fake provider for tests | [Demo and fake provider](docs/demo.md) |
| Latency targets and methodology | [Benchmarks](docs/benchmarks.md) |
| Checksums, signatures, SBOM and provenance | [Verifying a release](docs/release-verification.md) |
| Threats and the tests behind each control | [Threat model](docs/security/threat-model.md) |
| Why the main designs are the way they are | [Architecture decisions](docs/adr/) |

## Verifying a release

Every archive and the image digest are signed with Cosign in keyless mode by the release workflow. Check the signature against the workflow identity and the issuer, never the signature alone:

```sh
VERSION=0.6.0
cosign verify-blob \
  --bundle "comporta_${VERSION}_linux_amd64.tar.gz.sigstore.json" \
  --certificate-identity "https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "comporta_${VERSION}_linux_amd64.tar.gz"
```

Use the image by the digest listed in `comporta_<version>_manifest.json`, not by tag. [docs/release-verification.md](docs/release-verification.md) covers checksums, the image, the SBOMs and the provenance.

## Comparison with LiteLLM

[LiteLLM](https://github.com/BerriAI/litellm) is the most complete open-source LLM gateway: it speaks to well over a hundred providers and has a large ecosystem of integrations. If you need many providers, or a feature Comporta does not have, use it. Comporta makes a narrower set of trade-offs:

| | Comporta | LiteLLM |
|---|---|---|
| Scope | Anthropic and OpenAI wire formats, with translation between them | Unified interface to many providers |
| Deployment | One static Go binary, SQLite by default; Postgres and Redis only for several replicas | Python service; its proxy keeps keys and spend in a database |
| Budgets under concurrency | Worst-case reservations before sending; overshoot bounded by the largest reservation in flight | See its documentation for its budget semantics |
| Prompt content | Never stored or logged, with no option to enable it; checked by a privacy test | Configurable logging and callbacks |
| End-user identity | Stored only as an app-scoped HMAC pseudonym | Tracked per end user; see its documentation |
| Sensitive data | Built-in detection of Brazilian documents, cards, PIX keys and secrets, in memory | Through guardrail integrations |
| Supply chain | Signed releases with SBOM and provenance, threat model mapped to tests | See its release process |

The rows describe Comporta's documented and tested behavior. For LiteLLM's current features, read its documentation, which changes often.

## Contributing

Contributions are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains the setup with [Task](https://taskfile.dev), the checks every pull request passes and how releases are made. Please follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Do not open public issues for vulnerabilities. [SECURITY.md](SECURITY.md) explains how to report one privately and what to expect.

## License

Comporta is licensed under the [Apache License 2.0](LICENSE).
