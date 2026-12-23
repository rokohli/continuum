#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${PLAYWRIGHT_BASE_URL:-http://localhost:3000}"
API_URL="${PLAYWRIGHT_API_URL:-}"
EXPECTED_REVISION="${EXPECTED_REVISION:-}"
READONLY="${CONTINUUM_SMOKE_READONLY:-0}"
REPORT_DIR="${CONTINUUM_VERIFICATION_DIR:-.continuum/verification}"

mkdir -p "$REPORT_DIR"

if [ -n "$API_URL" ]; then
  HEALTH_URL="${API_URL%/}/health/ready"
else
  HEALTH_URL="${BASE_URL%/}/api/health/ready"
fi

echo "Checking API readiness at $HEALTH_URL..."
HEALTH_JSON=$(curl -fsS --retry 10 --retry-delay 2 --retry-all-errors "$HEALTH_URL")
echo "API health response: $HEALTH_JSON"

WEB_HEADERS=$(curl -fsSI --retry 10 --retry-delay 2 --retry-all-errors "${BASE_URL%/}/")
WEB_REV=$(printf '%s\n' "$WEB_HEADERS" | awk -F': ' 'tolower($1)=="x-continuum-revision" {gsub(/\r/,"",$2); print $2}' | tail -n1)
API_REV=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1]).get("revision",""))' "$HEALTH_JSON")
API_SCHEMA=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1]).get("schema",""))' "$HEALTH_JSON")

echo "Running revisions -> web=${WEB_REV:-unknown}, api=${API_REV:-unknown}, schema=${API_SCHEMA:-unknown}"

if [ -n "$EXPECTED_REVISION" ]; then
  if [ "$API_REV" != "$EXPECTED_REVISION" ] || [ "${WEB_REV:-}" != "$EXPECTED_REVISION" ]; then
    echo "ERROR: Revision mismatch. Expected=$EXPECTED_REVISION, Web=${WEB_REV:-missing}, API=${API_REV:-missing}" >&2
    exit 1
  fi
fi

echo "Running unmocked Playwright live smoke suite against $BASE_URL (readonly=$READONLY)..."
PLAYWRIGHT_BASE_URL="$BASE_URL" \
PLAYWRIGHT_API_URL="$API_URL" \
EXPECTED_REVISION="$EXPECTED_REVISION" \
CONTINUUM_SMOKE_READONLY="$READONLY" \
npm --prefix frontend run e2e -- tests/live-smoke.spec.ts --grep "@smoke"

STAMP=$(date -u +%Y%m%dT%H%M%SZ)
SUMMARY_FILE="$REPORT_DIR/smoke-${STAMP}.json"
python3 - <<PY > "$SUMMARY_FILE"
import json
print(json.dumps({
  "timestamp_utc": "$STAMP",
  "base_url": "$BASE_URL",
  "health_url": "$HEALTH_URL",
  "expected_revision": "$EXPECTED_REVISION" or None,
  "web_revision": "$WEB_REV" or None,
  "api_revision": "$API_REV" or None,
  "schema": "$API_SCHEMA" or None,
  "readonly_smoke": "$READONLY" == "1",
  "status": "PASS",
}, indent=2))
PY
echo "Verification summary saved to $SUMMARY_FILE"
