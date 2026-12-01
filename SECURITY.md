# Security policy

## Supported versions

Comporta is in development. Security fixes go to the latest release only; there are no maintained older branches.

| Version | Supported |
|---|---|
| Latest release | Yes |
| Older releases | No, upgrade to the latest |

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub: open the repository's **Security** tab and choose **Report a vulnerability**. This creates a private advisory visible only to you and the maintainers.

Do not open a public issue, pull request or discussion for a vulnerability, and do not include real provider keys, app keys, admin tokens or personal data in the report. Synthetic values are enough to reproduce a problem.

A useful report says:

- the version or commit,
- the configuration involved, with secrets removed,
- the steps to reproduce and what you expected instead,
- the impact you see (for example: bypass of a budget, disclosure of content, authentication bypass).

## What to expect

- Acknowledgement within 7 days.
- An assessment and, when confirmed, a plan for a fix within 30 days. Complex issues may take longer; you will be kept informed.
- Credit in the advisory and release notes if you want it.

Fixes are released as a new version with a GitHub security advisory. Releases are signed and carry SBOM and provenance; see [docs/release-verification.md](docs/release-verification.md).

## Scope

In scope: the `comporta` binary and container image, the Helm chart, the release and CI workflows of this repository, and the documentation of security controls.

Out of scope: vulnerabilities in LLM providers themselves, attacks that require an operator to publish the admin listener without TLS on an untrusted network, and denial of service through traffic volume alone against a gateway without limits configured.

The threat model in [docs/security/threat-model.md](docs/security/threat-model.md) lists the protections Comporta claims and the tests that back them.
