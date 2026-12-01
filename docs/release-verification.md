# Verifying a release

Every Comporta release is built by the [release workflow](../.github/workflows/release.yml) from a protected `vMAJOR.MINOR.PATCH` tag on `main`. Each archive, SBOM, the checksum file and the release manifest come with a Sigstore bundle, and the container image is signed by digest. The signatures are keyless: they bind each file to the identity of that workflow through a short-lived certificate from GitHub's OIDC issuer, so there is no project key to steal. SLSA provenance is published as a GitHub artifact attestation for every archive and for the image.

A verification is only meaningful when it checks **both** the identity and the issuer below. A signature from any other workflow, repository or issuer proves nothing about Comporta.

| What | Expected value |
|---|---|
| Certificate identity | `https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v<version>` |
| OIDC issuer | `https://token.actions.githubusercontent.com` |

The examples use version `0.6.0` on Linux amd64. Replace the version, the platform and the image digest with the ones you install.

## What a release contains

| File | Content |
|---|---|
| `comporta_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) | The binary and the README, for linux, darwin and windows on amd64 and arm64 |
| `comporta_<version>_<os>_<arch>.spdx.json` | SPDX SBOM of the archive |
| `comporta_<version>_image.spdx.json` | SPDX SBOM of the image |
| `comporta_<version>_checksums.txt` | SHA-256 of every archive and archive SBOM |
| `comporta_<version>_manifest.json` | Name, platform, SHA-256, SBOM and bundle of each archive, and the image repository, digest and platforms |
| `<file>.sigstore.json` | Sigstore bundle of each file above |

## 1. Checksums

```sh
VERSION=0.6.0
gh release download "v$VERSION" --repo JoaoVictorVM/comporta --dir comporta-release
cd comporta-release
sha256sum --check --ignore-missing "comporta_${VERSION}_checksums.txt"
```

A checksum alone detects a corrupted download, not a replaced one: verify the signature of the checksum file too (next step).

## 2. Signatures of the files

```sh
cosign verify-blob \
  --bundle "comporta_${VERSION}_linux_amd64.tar.gz.sigstore.json" \
  --certificate-identity "https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "comporta_${VERSION}_linux_amd64.tar.gz"

cosign verify-blob \
  --bundle "comporta_${VERSION}_checksums.txt.sigstore.json" \
  --certificate-identity "https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "comporta_${VERSION}_checksums.txt"
```

To accept any release tag of this workflow and nothing else, `--certificate-identity-regexp '^https://github\.com/JoaoVictorVM/comporta/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'` can replace `--certificate-identity`. Never use a pattern that matches other repositories or workflows.

## 3. The image, by digest

Look up the digest in the release manifest and always use it, never a tag:

```sh
DIGEST="$(jq -r .image.digest "comporta_${VERSION}_manifest.json")"
IMAGE="ghcr.io/joaovictorvm/comporta@${DIGEST}"

cosign verify \
  --certificate-identity "https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "$IMAGE"

cosign verify-attestation --type spdxjson \
  --certificate-identity "https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "$IMAGE"

docker pull "$IMAGE"
```

The image tags (`ghcr.io/joaovictorvm/comporta:<version>` and, for stable releases, `latest`) are added only after the release passed verification, and they are a convenience: tags can move, digests cannot.

## 4. Provenance

```sh
gh attestation verify "comporta_${VERSION}_linux_amd64.tar.gz" \
  --repo JoaoVictorVM/comporta \
  --signer-workflow JoaoVictorVM/comporta/.github/workflows/release.yml

gh attestation verify "oci://${IMAGE}" \
  --repo JoaoVictorVM/comporta \
  --signer-workflow JoaoVictorVM/comporta/.github/workflows/release.yml
```

The attestation states the repository, workflow, commit and runner that built the subject. It proves where the artifact was built; it does not claim a SLSA level beyond what the verifier reports.

## 5. SBOM

```sh
cosign verify-blob \
  --bundle "comporta_${VERSION}_linux_amd64.spdx.json.sigstore.json" \
  --certificate-identity "https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "comporta_${VERSION}_linux_amd64.spdx.json"

jq '.artifacts[] | select(.os == "linux" and .arch == "amd64")' "comporta_${VERSION}_manifest.json"
```

The manifest pairs each archive with its SBOM and bundle. Its own bundle is `comporta_<version>_manifest.json.sigstore.json`; verify it like any other file before trusting what it lists.

## How the release workflow checks itself

Before publishing, the workflow downloads the draft release and runs `scripts/release-verify.sh`, which executes the commands above for every file and for the image. Only then are the image tags added and the release made public. A failure deletes the draft; a published version is never replaced.
