#!/usr/bin/env bash
# Refuses a release before anything is built or signed unless:
#   - the tag is vMAJOR.MINOR.PATCH, optionally with a prerelease suffix;
#   - the tagged commit is on main;
#   - no release exists for the tag (a version is never published twice);
#   - every check run on the commit succeeded, and the required ones ran.
#
#   scripts/release-preflight.sh <tag> <commit>
#
# Writes version, prerelease and image to $GITHUB_OUTPUT when it is set.
set -euo pipefail
tag="$1"
commit="$2"

if ! [[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "tag $tag is not vMAJOR.MINOR.PATCH" >&2
  exit 1
fi
version="${tag#v}"
prerelease=false
[[ "$version" == *-* ]] && prerelease=true

if [ "$(git rev-parse "$tag^{commit}")" != "$commit" ]; then
  echo "tag $tag does not point at $commit" >&2
  exit 1
fi
git fetch --quiet origin main
if ! git merge-base --is-ancestor "$commit" origin/main; then
  echo "commit $commit is not on main" >&2
  exit 1
fi

if gh release view "$tag" --repo "$GITHUB_REPOSITORY" > /dev/null 2>&1; then
  echo "a release for $tag already exists; publish a new version instead" >&2
  exit 1
fi

required=(
  "Lint" "Coverage of critical packages" "Fuzz (short)" "Race detector" "Scanners"
  "gosec" "CodeQL" "Workflow and threat model checks" "Panel scan"
  "Benchmark comparison" "Load scenario" "Concurrency invariant" "Release dry run"
)
runs="$(gh api --paginate "repos/$GITHUB_REPOSITORY/commits/$commit/check-runs?per_page=100" \
  --jq '.check_runs[] | select(.app.slug == "github-actions") | [.name, .status, (.conclusion // "")] | @tsv')"
failed="$(printf '%s\n' "$runs" | awk -F'\t' '$1 !~ /^(Tag, main and required checks)$/ && ($2 != "completed" || ($3 != "success" && $3 != "skipped" && $3 != "neutral"))')"
if [ -n "$failed" ]; then
  echo "check runs that did not succeed on $commit:" >&2
  printf '%s\n' "$failed" >&2
  exit 1
fi
for name in "${required[@]}"; do
  if ! printf '%s\n' "$runs" | awk -F'\t' -v n="$name" '$1 == n && $3 == "success" { found = 1 } END { exit !found }'; then
    echo "required check \"$name\" did not succeed on $commit" >&2
    exit 1
  fi
done

owner="$(printf '%s' "${GITHUB_REPOSITORY%%/*}" | tr '[:upper:]' '[:lower:]')"
image="ghcr.io/$owner/comporta"
echo "release $version (prerelease: $prerelease) of $commit, image $image"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  {
    echo "version=$version"
    echo "prerelease=$prerelease"
    echo "image=$image"
  } >> "$GITHUB_OUTPUT"
fi
