# Contributing to Comporta

Thank you for helping. This guide covers setup, the checks every change must pass and how releases are made. Everyone taking part is expected to follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## Setup

- Go at the exact version in `go.mod`.
- [Task](https://taskfile.dev) for the local commands. `task --list` shows them all.
- Docker for container, distributed and Kubernetes tests, and for the ZAP scan.
- A C toolchain only for the race detector (`task test-race`).

```sh
task check      # formatting, panel assets, vet, tests, privacy canary, examples, govulncheck, gitleaks
task quality    # quality gate tools, workflow pinning and fuzz target inventory
```

## Development notes

The repository uses [Task](https://taskfile.dev). `task --list` shows the available tasks, and `task check` runs formatting, static checks, tests, example validation and the vulnerability and secret scanners. The panel's generated files are committed: after changing a `.templ` file or the stylesheet run `task panel-assets`, which uses templ 0.3.1118 through `go run` and downloads the Tailwind CSS standalone CLI 4.3.5 once into `bin/`, checking it against the checksum of its release; `task panel-check` fails when the committed output differs. The race detector needs a C toolchain: `task test-race`. `task test-privacy` runs the privacy test, `task test-sdk` runs the official Python SDKs at the versions pinned in `tests/sdk/requirements.txt`, and `task test-container` builds the image and verifies its restrictions, `task test-distributed` runs the shared stores and two `serve` processes against real Postgres and Redis containers, `task chart` checks the Helm chart and `task test-kubernetes` installs it on a throwaway kind cluster; none of them needs provider credentials. A test that adds a prompt builds it with `internal/testkit`, or the marked `prompt` helper in the SDK suite, and new destinations for data go in `tests/privacy/coverage.json` in the same change.

`go test ./tests/integration -run '^$' -bench '^BenchmarkHTTPMetering$' -benchtime 500x` compares real HTTP and streaming latency with and without durable accounting and reports p95/TTFB. Sync latency depends on the deployment filesystem, so use low-latency local storage and measure there. This diagnostic does not certify the sustained 200 requests/second, five-minute load target.

## Checks on every pull request

CI runs these, and a pull request is merged only when they pass:

| Area | What runs | Local equivalent |
|---|---|---|
| Tests | `go test ./...` on Ubuntu, Windows and macOS, the race detector, the privacy canary, SDK compatibility, container, distributed and Kubernetes suites | `task test`, `task test-race`, `task test-privacy` |
| Lint | `gofmt`, `go vet`, golangci-lint | `task fmt-check`, `task lint` |
| Coverage | 90% of statements per package in `internal/limits`, `internal/auth`, `internal/responsecache` and `internal/proxy` | `task coverage` |
| Mutation | gremlins on the same packages, 70% score per package | `task mutation PKG=internal/limits` |
| Properties and leaks | rapid property tests and goleak lifecycle tests, part of the test suite | `task test` |
| Fuzzing | each required fuzz target for 30 seconds | `task fuzz` |
| Security | govulncheck, gosec, gitleaks, CodeQL, OWASP ZAP against an ephemeral panel | `task security`, `task zap` |
| Performance | benchstat on declared benchmarks (base and head on the same runner) and the k6 latency scenario | `task bench-compare`, `task k6` |
| Documentation | every threat in the threat model links to a test that exists | `task quality` |
| Release | snapshot of the six archives with SBOMs, the multi-architecture image built without pushing, the manifest validated, and each archive run natively on its platform | `task release-check` |

A failing gate is fixed, not silenced. Scanner exceptions need a minimal suppression next to the code or rule, a written justification and, where possible, a test that covers the risk.

## Every bug fix needs a regression test

A pull request that fixes a bug must add a test that fails without the fix and passes with it. Name the test after the behavior, not the issue number. If a test is truly impossible (for example, a race in a third-party tool), explain why in the pull request.

## Code and commits

- Keep changes focused; one logical change per commit.
- Commit messages follow Conventional Commits (`feat`, `fix`, `refactor`, `test`, `docs`, `build`, `ci`, `chore`, ...).
- Comments explain why, not what.
- New dependencies must be justified, pinned and pass the scanners.
- GitHub Actions are pinned by full commit SHA with the version in a comment; container images by digest. CI rejects anything else.
- Never commit real keys, tokens or personal data, including in tests. Use synthetic values assembled at run time when a scanner would match them.

## Security issues

Do not open public issues for vulnerabilities. See [SECURITY.md](SECURITY.md).

## Releases

Releases are made only from GitHub Actions:

1. All required checks pass on `main`.
2. A maintainer pushes a tag `vMAJOR.MINOR.PATCH` that points to a commit on `main`. Tag rules prevent moving or deleting it.
3. The release workflow builds six archives and a multi-architecture image, generates SBOMs, signs everything with Cosign keyless, attests provenance and publishes the release as a draft.
4. The workflow downloads the draft assets, verifies checksums, signatures, attestations and SBOMs as a consumer would, and only then publishes the release.

A published version is never rebuilt or replaced; a fix requires a new version. The verification commands for users are in [docs/release-verification.md](docs/release-verification.md).

## License

By contributing, you agree that your contributions are licensed under the [Apache License 2.0](LICENSE).
