#!/usr/bin/env bash
# Compares the declared benchmarks of two checkouts on this machine.
#
#   scripts/bench-compare.sh <base dir> <head dir> <output dir>
#
# The plan comes from the head's quality/benchmarks.yaml. Each round runs every
# declared package once in base and once in head, alternating, so that drift
# of the machine affects both sides alike. The raw outputs and the benchstat
# comparison (text and CSV) are written to the output directory, and the gate
# decides from the CSV.
set -euo pipefail
base="$(cd "$1" && pwd)"
head="$(cd "$2" && pwd)"
out="$3"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
: > "$out/base.txt"
: > "$out/head.txt"

plan="$(cd "$head" && go run ./cmd/qualitygate benchmark -plan)"
count="$(printf '%s\n' "$plan" | head -n1 | cut -d' ' -f1)"
[ -n "$count" ] || { echo "empty benchmark plan" >&2; exit 1; }

for round in $(seq 1 "$count"); do
  echo "round $round of $count"
  while read -r _ benchtime pkg pattern; do
    for side in base head; do
      dir="$base"
      [ "$side" = head ] && dir="$head"
      # A package or benchmark missing on one side leaves that side without
      # results, and the gate fails it as an incompatible baseline.
      (cd "$dir" && go test -run '^$' -bench "$pattern" -benchmem -benchtime "$benchtime" -count 1 "$pkg") \
        >> "$out/$side.txt" 2>&1 || echo "go test failed for $pkg on $side" >&2
    done
  done <<< "$plan"
done

benchstat="go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261117185222-4febdb082b2c"
(cd "$head" && $benchstat "$out/base.txt" "$out/head.txt") > "$out/benchstat.txt"
(cd "$head" && $benchstat -format csv "$out/base.txt" "$out/head.txt") > "$out/benchstat.csv"
cat "$out/benchstat.txt"
