# ADR 0013: Keyless signing and provenance for releases

## Status

Accepted.

## Context

Users run the Comporta binary or image with access to provider keys, app keys and usage data. They need to verify that what they downloaded was built by this repository's release workflow from a known commit, and not swapped on the way. A project-held signing key would have to be stored, rotated and protected, and its theft would be invisible.

## Decision

Releases are built by GitHub Actions from protected `vMAJOR.MINOR.PATCH` tags that point to commits on `main`. Six archives (Linux, macOS and Windows on amd64 and arm64), their SPDX SBOMs and a multi-architecture image on GHCR are produced. Every archive, SBOM, checksum file and the image manifest digest are signed with Cosign in keyless mode: the signature is bound to the workflow identity through a short-lived certificate from the GitHub OIDC issuer and recorded in a Sigstore bundle. SLSA provenance is attached as GitHub artifact attestations for the archives and the image. Signing and attestation jobs hold the OIDC token and do not check out or run repository code; publishing jobs hold write permissions and no OIDC token. The release is created as a draft, verified as a consumer would verify it, and only then published.

## Alternatives

- **A long-lived signing key in repository secrets:** works offline, but must be protected and rotated, and a stolen key signs anything silently.
- **Checksums only:** detects corruption, not a replaced file together with its checksum.
- **Signing tags instead of digests:** tags move; signatures and verification commands always use digests.

## Consequences

- Verification needs Cosign or the GitHub CLI and the expected identity: the release workflow of this repository and the issuer `https://token.actions.githubusercontent.com`.
- A release cannot be signed outside GitHub Actions; a broken workflow blocks releases instead of falling back to unsigned artifacts.
- A tag that moves after release does not change published assets; a fix requires a new version.
