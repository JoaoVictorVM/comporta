#!/usr/bin/env bash
# Verifies a downloaded release as a user would, with the commands of
# docs/release-verification.md:
#
#   scripts/release-verify.sh <download dir> <version> <image@sha256:digest>
#
# Needs cosign, gh and Go. CERT_IDENTITY and CERT_ISSUER name the expected
# workflow identity and OIDC issuer.
set -euo pipefail
dir="$1"
version="$2"
ref="$3"
: "${CERT_IDENTITY:?}" "${CERT_ISSUER:?}"
repo="${GITHUB_REPOSITORY:?}"

# The manifest names every file; all of them must be present, and each
# archive must match its checksum line.
go run ./cmd/qualitygate release-manifest -dir "$dir" -version "$version" \
  -commit "$(jq -r .commit "$dir/comporta_${version}_manifest.json")" \
  -workflow "$(jq -r .generated_from "$dir/comporta_${version}_manifest.json")" \
  -image "${ref%@*}" -digest "${ref#*@}" -check > /dev/null

(cd "$dir" && sha256sum --check --strict "comporta_${version}_checksums.txt")

for file in "$dir"/*; do
  case "$file" in *.sigstore.json) continue ;; esac
  cosign verify-blob --bundle "$file.sigstore.json" \
    --certificate-identity "$CERT_IDENTITY" --certificate-oidc-issuer "$CERT_ISSUER" "$file"
done

for archive in "$dir"/*.tar.gz "$dir"/*.zip; do
  gh attestation verify "$archive" --repo "$repo" --signer-workflow "$repo/.github/workflows/release.yml"
done

cosign verify --certificate-identity "$CERT_IDENTITY" --certificate-oidc-issuer "$CERT_ISSUER" "$ref" > /dev/null
cosign verify-attestation --type spdxjson \
  --certificate-identity "$CERT_IDENTITY" --certificate-oidc-issuer "$CERT_ISSUER" "$ref" > /dev/null
gh attestation verify "oci://$ref" --repo "$repo" --signer-workflow "$repo/.github/workflows/release.yml"

# Each archive SBOM must describe its own archive.
for sbom in "$dir"/comporta_"$version"_*_*.spdx.json; do
  archive="$(basename "$sbom" .spdx.json)"
  [ -e "$dir/$archive.tar.gz" ] || [ -e "$dir/$archive.zip" ] || { echo "SBOM $sbom has no archive" >&2; exit 1; }
  jq -e --arg a "$archive" '.name | contains($a)' "$sbom" > /dev/null || { echo "SBOM $sbom does not name $archive" >&2; exit 1; }
done
echo "release $version verified"
