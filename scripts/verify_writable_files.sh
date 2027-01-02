#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
REPORT_DIR="${CONTINUUM_VERIFICATION_DIR:-$REPO_ROOT/.continuum/verification}"
EXPECTED_REVISION="${EXPECTED_REVISION:-$(git -C "$REPO_ROOT" rev-parse --short HEAD)}"
BUILD_TIME="${CONTINUUM_BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
STAMP_LOWER="$(printf '%s' "$STAMP" | tr '[:upper:]' '[:lower:]')"
RAND="$(python3 -c 'import secrets; print(secrets.token_hex(3))')"
PROJECT="continuum-p208-${STAMP_LOWER}-${RAND}"

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "ERROR: Required command '$1' is missing." >&2
    exit 1
  fi
}

for cmd in docker python3 curl openssl node npm git; do
  require_cmd "$cmd"
done

if ! docker compose version >/dev/null 2>&1; then
  echo "ERROR: Docker Compose v2+ ('docker compose') is required." >&2
  exit 1
fi

if ! docker info >/dev/null 2>&1; then
  echo "ERROR: Docker daemon is not reachable." >&2
  exit 1
fi

for f in compose.yaml compose.files.yaml compose.files-write.yaml frontend/tests/personal-actions.spec.ts; do
  if [ ! -f "$REPO_ROOT/$f" ]; then
    echo "ERROR: Missing required file: $REPO_ROOT/$f" >&2
    exit 1
  fi
done

if [ ! -d "$REPO_ROOT/frontend/node_modules/@playwright/test" ]; then
  echo "ERROR: frontend/node_modules/@playwright/test is missing. Run 'npm --prefix frontend ci' first." >&2
  exit 1
fi

mkdir -p "$REPORT_DIR"

TMP_RAW="$(mktemp -d "${TMPDIR:-/tmp}/continuum-p208.XXXXXX")"
TMP_ROOT="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$TMP_RAW")"
FILES_ROOT="$TMP_ROOT/files"
CODING_DIR="$TMP_ROOT/coding"
BACKUPS_DIR="$TMP_ROOT/backups"
ENV_FILE="$TMP_ROOT/.env"
OVERRIDE_FILE="$TMP_ROOT/compose.override.yaml"
COOKIE_JAR="$TMP_ROOT/cookies.txt"
PW_JSON="$TMP_ROOT/playwright-result.json"
SPEC_RESULT_JSON="$TMP_ROOT/spec-result.json"
SCREENSHOT_FILE="$REPORT_DIR/p2-08-writable-file-${STAMP}-${RAND}.png"
REPORT_FILE="$REPORT_DIR/p2-08-writable-file-${STAMP}-${RAND}.json"

API_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
WEB_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
while [ "$WEB_PORT" = "$API_PORT" ]; do
  WEB_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
done

BASE_URL="http://127.0.0.1:${WEB_PORT}"
API_URL="http://127.0.0.1:${API_PORT}"
TEST_EMAIL="p208-${STAMP_LOWER}-${RAND}@example.test"
TEST_PASSWORD="Disposable-p208-$(openssl rand -hex 12)"
POSTGRES_PASSWORD="$(openssl rand -hex 20)"
CONTINUUM_KEY="$(openssl rand -hex 32)"
LOCAL_UID="$(id -u)"
LOCAL_GID="$(id -g)"
PLACEHOLDER_OWNER="00000000-0000-0000-0000-000000000000"
ACCOUNT_UUID=""
ACCOUNT_DELETED="false"
COMPOSE_CLEANED="false"
TMP_CLEANED="false"
STARTED_COMPOSE="false"
CREATED_DUMMY_ENV="false"

# Compose requires base env_file path to exist before override merges in some setups;
# only track it if absent so we never modify an existing .env.
if [ ! -e "$REPO_ROOT/.env" ]; then
  BASE_ENV_NEEDED=1
else
  BASE_ENV_NEEDED=0
fi

compose_cmd() {
  local owner_uuid="$1"
  shift
  CONTINUUM_REVISION="$EXPECTED_REVISION" \
  CONTINUUM_BUILD_TIME="$BUILD_TIME" \
  CONTINUUM_FILES_ROOT="$FILES_ROOT" \
  CONTINUUM_FILES_OWNER="$owner_uuid" \
  POSTGRES_PASSWORD="$POSTGRES_PASSWORD" \
  LOCAL_UID="$LOCAL_UID" \
  LOCAL_GID="$LOCAL_GID" \
  WEB_PORT="$WEB_PORT" \
  API_PORT="$API_PORT" \
  CONTINUUM_TEST_MODE="1" \
  CONTINUUM_AUTH_RATE_LIMIT="200" \
  docker compose \
    --project-name "$PROJECT" \
    --project-directory "$REPO_ROOT" \
    --env-file "$ENV_FILE" \
    -f "$REPO_ROOT/compose.yaml" \
    -f "$OVERRIDE_FILE" \
    -f "$REPO_ROOT/compose.files.yaml" \
    -f "$REPO_ROOT/compose.files-write.yaml" \
    "$@"
}

cleanup() {
  local rc=$?
  set +e
  if [ "$ACCOUNT_DELETED" != "true" ] && [ -s "$COOKIE_JAR" ] && [ -n "$ACCOUNT_UUID" ]; then
    local del_status
    del_status="$(curl -sS -o /dev/null -w "%{http_code}" \
      -X DELETE "${API_URL}/api/me" \
      -H "Origin: ${BASE_URL}" \
      -H "Content-Type: application/json" \
      -b "$COOKIE_JAR" \
      -d '{"confirmation":"DELETE"}' 2>/dev/null || echo "000")"
    if [ "$del_status" = "200" ] || [ "$del_status" = "401" ]; then
      ACCOUNT_DELETED="true"
      echo "Cleanup: deleted disposable account (HTTP $del_status)."
    fi
  fi
  if [ "$STARTED_COMPOSE" = "true" ]; then
    echo "Cleanup: tearing down Compose project $PROJECT and its dedicated volume..."
    if compose_cmd "${ACCOUNT_UUID:-$PLACEHOLDER_OWNER}" down --volumes --remove-orphans >/dev/null 2>&1; then
      COMPOSE_CLEANED="true"
      echo "Cleanup: Compose project $PROJECT removed."
    else
      echo "WARNING: Failed to tear down Compose project $PROJECT." >&2
    fi
  fi
  if [ "$CREATED_DUMMY_ENV" = "true" ] && [ -f "$REPO_ROOT/.env" ]; then
    rm -f "$REPO_ROOT/.env"
  fi
  if [ -d "$TMP_ROOT" ]; then
    rm -rf "$TMP_ROOT"
    if [ ! -d "$TMP_ROOT" ]; then
      TMP_CLEANED="true"
      echo "Cleanup: removed temporary directory $TMP_ROOT."
    fi
  fi
  if [ "$rc" -ne 0 ]; then
    echo "Run FAILED (exit $rc). Project=$PROJECT, compose_cleaned=$COMPOSE_CLEANED, tmp_cleaned=$TMP_CLEANED" >&2
  fi
  exit "$rc"
}
trap cleanup EXIT INT TERM

mkdir -p "$FILES_ROOT/work" "$CODING_DIR/registry" "$BACKUPS_DIR"
chmod 755 "$TMP_ROOT" "$FILES_ROOT" "$FILES_ROOT/work" "$CODING_DIR" "$CODING_DIR/registry" "$BACKUPS_DIR"

umask 077
cat > "$ENV_FILE" <<EOF
CONTINUUM_KEY=$CONTINUUM_KEY
POSTGRES_PASSWORD=$POSTGRES_PASSWORD
DATABASE_URL=postgres://continuum:${POSTGRES_PASSWORD}@db:5432/continuum?sslmode=disable
LOCAL_UID=$LOCAL_UID
LOCAL_GID=$LOCAL_GID
WEB_ORIGIN=$BASE_URL
API_ORIGIN=$API_URL
OLLAMA_URL=http://host.docker.internal:11434
WEB_PORT=$WEB_PORT
API_PORT=$API_PORT
CONTINUUM_TEST_MODE=1
CONTINUUM_AUTH_RATE_LIMIT=200
EOF

cat > "$OVERRIDE_FILE" <<EOF
services:
  api:
    env_file: !override
      - ${ENV_FILE}
    volumes: !override
      - ${CODING_DIR}/registry:/coding-registry:ro
      - ${BACKUPS_DIR}:/backups:ro
  worker:
    env_file: !override
      - ${ENV_FILE}
    volumes: !override
      - ${CODING_DIR}:/coding
EOF

# If the repo has no .env, check whether compose parses without it; create an empty temp placeholder only if required.
if [ "$BASE_ENV_NEEDED" -eq 1 ]; then
  if ! compose_cmd "$PLACEHOLDER_OWNER" config >/dev/null 2>&1; then
    : > "$REPO_ROOT/.env"
    chmod 600 "$REPO_ROOT/.env"
    CREATED_DUMMY_ENV="true"
  fi
fi

# Verify merged config preserves api=ro and worker=rw before starting anything.
MERGED_CONFIG_FILE="$TMP_ROOT/merged-config.json"
compose_cmd "$PLACEHOLDER_OWNER" config --format json > "$MERGED_CONFIG_FILE"
python3 - "$MERGED_CONFIG_FILE" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    cfg = json.load(f)
def mount_for(service):
    for m in cfg["services"][service].get("volumes", []):
        if m.get("target") == "/local-files":
            return m
    raise SystemExit(f"ERROR: missing /local-files mount on {service}")
api_m = mount_for("api")
worker_m = mount_for("worker")
if not api_m.get("read_only", False):
    raise SystemExit(f"ERROR: api /local-files mount must be read_only=true, got {api_m}")
if worker_m.get("read_only", False):
    raise SystemExit(f"ERROR: worker /local-files mount must be read_only=false, got {worker_m}")
if cfg["services"]["api"].get("environment", {}).get("CONTINUUM_FILES_ENABLE_WRITES") != "1":
    raise SystemExit("ERROR: api CONTINUUM_FILES_ENABLE_WRITES must be '1'")
if cfg["services"]["worker"].get("environment", {}).get("CONTINUUM_FILES_ENABLE_WRITES") != "1":
    raise SystemExit("ERROR: worker CONTINUUM_FILES_ENABLE_WRITES must be '1'")
print("Compose config verified: api /local-files read-only, worker /local-files writable.")
PY

echo "Starting disposable Compose stack: project=$PROJECT web=$BASE_URL api=$API_URL rev=$EXPECTED_REVISION"
STARTED_COMPOSE="true"
compose_cmd "$PLACEHOLDER_OWNER" build api worker web
compose_cmd "$PLACEHOLDER_OWNER" up -d --no-build db api

echo "Waiting for API readiness to bootstrap disposable account..."
curl -fsS --retry 30 --retry-delay 1 --retry-all-errors "${API_URL}/health/ready" >/dev/null

REGISTER_BODY="$(python3 -c 'import json,sys; print(json.dumps({"email": sys.argv[1], "password": sys.argv[2]}))' "$TEST_EMAIL" "$TEST_PASSWORD")"
REGISTER_JSON="$(curl -fsS -c "$COOKIE_JAR" \
  -X POST "${API_URL}/api/auth/register" \
  -H "Origin: ${BASE_URL}" \
  -H "Content-Type: application/json" \
  -d "$REGISTER_BODY")"

ACCOUNT_UUID="$(python3 -c 'import json,sys; d=json.load(sys.stdin); uid=d.get("id",""); assert len(uid)==36, d; print(uid)' <<< "$REGISTER_JSON")"
echo "Bootstrapped disposable account: email=$TEST_EMAIL uuid=$ACCOUNT_UUID"

echo "Recreating api/worker and starting web with CONTINUUM_FILES_OWNER=$ACCOUNT_UUID..."
compose_cmd "$ACCOUNT_UUID" up -d --no-build --force-recreate api worker web

echo "Waiting for API and web readiness..."
HEALTH_JSON="$(curl -fsS --retry 30 --retry-delay 1 --retry-all-errors "${API_URL}/health/ready")"
WEB_HEADERS="$(curl -fsSI --retry 30 --retry-delay 1 --retry-all-errors "${BASE_URL}/")"
WEB_REV="$(printf '%s\n' "$WEB_HEADERS" | awk -F': ' 'tolower($1)=="x-continuum-revision" {gsub(/\r/,"",$2); print $2}' | tail -n1)"
API_REV="$(python3 -c 'import json,sys; print(json.loads(sys.argv[1]).get("revision",""))' "$HEALTH_JSON")"
API_SCHEMA="$(python3 -c 'import json,sys; print(json.loads(sys.argv[1]).get("schema",""))' "$HEALTH_JSON")"
echo "Stack ready -> web_rev=$WEB_REV api_rev=$API_REV schema=$API_SCHEMA"

if [ "$WEB_REV" != "$EXPECTED_REVISION" ] || [ "$API_REV" != "$EXPECTED_REVISION" ]; then
  echo "ERROR: Revision mismatch: expected=$EXPECTED_REVISION web=$WEB_REV api=$API_REV" >&2
  exit 1
fi

# Runtime container mount verification (docker inspect + read-only write refusal check on api).
API_CID="$(compose_cmd "$ACCOUNT_UUID" ps -q api)"
WORKER_CID="$(compose_cmd "$ACCOUNT_UUID" ps -q worker)"
MOUNT_CHECK_JSON="$(python3 - "$API_CID" "$WORKER_CID" <<'PY'
import json, subprocess, sys
def inspect_rw(cid):
    out = subprocess.check_output(["docker", "inspect", cid], text=True)
    mounts = json.loads(out)[0]["Mounts"]
    for m in mounts:
        if m.get("Destination") == "/local-files":
            return {"source": m.get("Source"), "rw": bool(m.get("RW")), "type": m.get("Type")}
    raise SystemExit(f"ERROR: container {cid} missing /local-files mount")
api_m = inspect_rw(sys.argv[1])
worker_m = inspect_rw(sys.argv[2])
if api_m["rw"]:
    raise SystemExit(f"ERROR: api container mount is writable: {api_m}")
if not worker_m["rw"]:
    raise SystemExit(f"ERROR: worker container mount is read-only: {worker_m}")
print(json.dumps({"api_mount_rw": api_m["rw"], "worker_mount_rw": worker_m["rw"]}))
PY
)"
RO_PROBE_OUT=""
if RO_PROBE_OUT="$(docker exec "$API_CID" sh -c 'touch /local-files/work/.ro-probe' 2>&1)"; then
  echo "ERROR: api container was able to write into /local-files/work!" >&2
  exit 1
fi
case "$RO_PROBE_OUT" in
  *"Read-only file system"*|*"read-only file system"*) ;;
  *)
    echo "ERROR: api read-only probe failed unexpectedly (expected Read-only file system): $RO_PROBE_OUT" >&2
    exit 1
    ;;
esac
echo "Runtime mount verified: api=/local-files RO (write rejected), worker=/local-files RW."

echo "Running unmocked Playwright spec personal-actions.spec.ts..."
PLAYWRIGHT_BASE_URL="$BASE_URL" \
PLAYWRIGHT_API_URL="$API_URL" \
EXPECTED_REVISION="$EXPECTED_REVISION" \
CONTINUUM_FILES_ROOT="$FILES_ROOT" \
CONTINUUM_PHASE4_BROWSER_EMAIL="$TEST_EMAIL" \
CONTINUUM_PHASE4_BROWSER_PASSWORD="$TEST_PASSWORD" \
CONTINUUM_PHASE4_REQUIRE_LIVE="1" \
CONTINUUM_PHASE4_RESULT_PATH="$SPEC_RESULT_JSON" \
CONTINUUM_PHASE4_SCREENSHOT_PATH="$SCREENSHOT_FILE" \
PLAYWRIGHT_JSON_OUTPUT_NAME="$PW_JSON" \
npm --prefix "$REPO_ROOT/frontend" run e2e -- tests/personal-actions.spec.ts --reporter=json

PW_STATS="$(python3 - "$PW_JSON" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    data = json.load(f)
stats = data.get("stats", {})
expected = int(stats.get("expected", 0))
unexpected = int(stats.get("unexpected", 0))
skipped = int(stats.get("skipped", 0))
flaky = int(stats.get("flaky", 0))
print(json.dumps({"expected": expected, "unexpected": unexpected, "skipped": skipped, "flaky": flaky}))
if expected < 1 or unexpected > 0 or skipped > 0 or flaky > 0:
    raise SystemExit(f"ERROR: personal-actions.spec.ts did not run cleanly without skips/retries: {stats}")
PY
)"

# Delete disposable account explicitly before teardown.
DEL_STATUS="$(curl -sS -o /dev/null -w "%{http_code}" \
  -X DELETE "${API_URL}/api/me" \
  -H "Origin: ${BASE_URL}" \
  -H "Content-Type: application/json" \
  -b "$COOKIE_JAR" \
  -d '{"confirmation":"DELETE"}')"
if [ "$DEL_STATUS" != "200" ]; then
  echo "ERROR: Expected HTTP 200 deleting disposable account, got $DEL_STATUS" >&2
  exit 1
fi
ACCOUNT_DELETED="true"
echo "Deleted disposable account (HTTP $DEL_STATUS)."

python3 - "$SPEC_RESULT_JSON" "$MOUNT_CHECK_JSON" "$PW_STATS" "$REPORT_FILE" \
  "$STAMP" "$PROJECT" "$EXPECTED_REVISION" "$WEB_REV" "$API_REV" "$API_SCHEMA" \
  "$BASE_URL" "$API_URL" "$SCREENSHOT_FILE" <<'PY'
import json, os, sys
with open(sys.argv[1]) as f:
    spec = json.load(f)
mounts = json.loads(sys.argv[2])
pw = json.loads(sys.argv[3])
report_path = sys.argv[4]
report = {
    "timestamp_utc": sys.argv[5],
    "compose_project": sys.argv[6],
    "expected_revision": sys.argv[7],
    "web_revision": sys.argv[8],
    "api_revision": sys.argv[9],
    "schema": sys.argv[10],
    "base_url": sys.argv[11],
    "api_url": sys.argv[12],
    "compose_layers": ["compose.yaml", "compose.files.yaml", "compose.files-write.yaml"],
    "mounts": mounts,
    "playwright_stats": pw,
    "spec_checks": spec,
    "screenshot": os.path.basename(sys.argv[13]),
    "status": "PASS",
}
with open(report_path, "w") as f:
    json.dump(report, f, indent=2)
    f.write("\n")
print(f"Saved sanitized report to {report_path}")
PY
