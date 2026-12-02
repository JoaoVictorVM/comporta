#!/usr/bin/env bash
# Fuzzes every target listed in $1 ("package Target" per line) for $2 each.
# A failure stops at once, so the crasher written by go test stays in place.
set -euo pipefail
targets="$1"
duration="$2"
if [ ! -s "$targets" ]; then
  echo "no fuzz target listed in $targets" >&2
  exit 1
fi
while read -r pkg target; do
  [ -n "$pkg" ] || continue
  echo "::group::$pkg $target"
  go test -run '^$' -fuzz "^${target}\$" -fuzztime "$duration" "./$pkg"
  echo "::endgroup::"
done < "$targets"
