# Repository settings checklist

Some protections are settings of the GitHub repository, not files, so CI cannot apply or prove them. A maintainer with admin access confirms each item before a release is accepted and records only the state and the settings URL here: never tokens, screenshots with private data or personal information.

Status values: `enabled`, `disabled`, `pending`.

| Setting | Where | Expected | Status | Confirmed on |
|---|---|---|---|---|
| Private vulnerability reporting | Settings > Code security > Private vulnerability reporting | Enabled | pending | |
| Dependabot alerts and security updates | Settings > Code security | Enabled | pending | |
| Secret scanning and push protection | Settings > Code security | Enabled | pending | |
| Code scanning (CodeQL results) | Security > Code scanning | Receiving results from `security.yml` | pending | |
| Branch ruleset for `main` | Settings > Rules > Rulesets | Pull request required, no force push, no deletion, required checks below | pending | |
| Required status checks on `main` | Branch ruleset | Every job listed below | pending | |
| Tag ruleset for `v*` | Settings > Rules > Rulesets | Only maintainers create; no update, no deletion, no force push | pending | |
| Actions permissions | Settings > Actions > General | Workflow token read-only by default; Actions cannot approve pull requests | pending | |
| Fork pull request workflows | Settings > Actions > General | Require approval for first-time contributors | pending | |
| GHCR package visibility | Package settings | Public, linked to this repository | pending | |
| Immutable releases | Settings > General > Releases | Enabled, if available for the repository | pending | |

## Required checks

Jobs that must pass on `main` before merge:

- `CI`: Test (ubuntu-latest), Test (windows-latest), Test (macos-latest), Lint, Panel assets, Demo recording, Race detector, SDK compatibility, Container, Distributed (Postgres and Redis), Helm chart on kind, Scanners, Coverage of critical packages, Mutation (each critical package), Fuzz (short), Release dry run, Release smoke (each platform)
- `Security`: gosec, CodeQL, Workflow and threat model checks
- `Performance`: Benchmark comparison, Load scenario, Concurrency invariant
- `ZAP`: Panel scan

The release workflow repeats a subset of this list before building anything (`scripts/release-preflight.sh`) and refuses a commit where any check run failed.

## How to check from the command line

```sh
gh api repos/{owner}/{repo} --jq '.security_and_analysis'
gh api repos/{owner}/{repo}/private-vulnerability-reporting
gh api repos/{owner}/{repo}/rulesets
```

The GitHub CLI fills `{owner}` and `{repo}` from the current checkout.
