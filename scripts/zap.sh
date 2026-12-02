#!/usr/bin/env bash
# Runs the ZAP scan of the admin panel locally, as the ZAP workflow does: an
# ephemeral panel with synthetic data on loopback, the session handed to ZAP
# through private files, then the severity gate on the SARIF report.
set -euo pipefail
image="ghcr.io/zaproxy/zaproxy:2.17.1@sha256:d0fa70b1d435b883ed66ab97f8b50a5406dc75e9fbaeef80a8884293c8f9437c"
work="$(mktemp -d)"
trap 'touch "$work/done"; kill "${harness:-0}" 2>/dev/null || true; rm -rf "$work"' EXIT
mkdir -p "$work/report"
chmod 0777 "$work/report"
go test -c -o "$work/security.test" ./tests/security
COMPORTA_ZAP_DIR="$work" "$work/security.test" -test.run '^TestServeForZAP$' -test.v > "$work/harness.log" 2>&1 &
harness=$!
for _ in $(seq 1 60); do
  [ -s "$work/cookie" ] && break
  sleep 1
done
[ -s "$work/cookie" ] || { cat "$work/harness.log" >&2; exit 1; }
ZAP_TARGET="$(cat "$work/url")" ZAP_COOKIE="$(cat "$work/cookie")" docker run --rm --network host --user root \
  -v "$PWD/quality:/zap/plan:ro" -v "$work/report:/zap/wrk/report" -e ZAP_TARGET -e ZAP_COOKIE "$image" \
  sh -c 'zap.sh -cmd \
    -config "replacer.full_list(0).description=session" \
    -config "replacer.full_list(0).enabled=true" \
    -config "replacer.full_list(0).matchtype=REQ_HEADER" \
    -config "replacer.full_list(0).matchstr=Cookie" \
    -config "replacer.full_list(0).regex=false" \
    -config "replacer.full_list(0).replacement=$ZAP_COOKIE" \
    -autorun /zap/plan/zap-plan.yaml'
touch "$work/done"
wait "$harness"
go run ./cmd/qualitygate sarif -report "$work/report/zap-report.sarif.json" -rules quality/zap-rules.conf
