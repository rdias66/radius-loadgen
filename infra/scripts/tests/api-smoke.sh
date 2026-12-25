#!/bin/sh
set -eu

API_URL=${API_URL:-http://127.0.0.1:${API_PORT:-8080}}
DB_CONTAINER=${DB_CONTAINER:-radius-postgres}
READY_TIMEOUT=${READY_TIMEOUT:-30}
RUN_SECONDS=${RUN_SECONDS:-10}

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

pass() {
    echo "PASS: $*"
}

api() {
    method=$1
    path=$2
    shift 2
    curl --silent --show-error --fail-with-body --max-time 30 -X "$method" "$@" "$API_URL$path"
}

query() {
    docker exec "$DB_CONTAINER" sh -c 'psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "$1"' query "$1"
}

counter() {
    printf '%s' "$report" | sed -n "s/.*\"$1\":\([0-9]*\).*/\1/p"
}

waited=0
until api GET /health >/dev/null 2>&1; do
    [ "$waited" -lt "$READY_TIMEOUT" ] || fail "API not ready at $API_URL after ${READY_TIMEOUT}s"
    sleep 1
    waited=$((waited + 1))
done

last_id=$(query 'SELECT COALESCE(MAX(radacctid), 0) FROM radacct') || fail "cannot query $DB_CONTAINER"

api POST /api/simulation/start -H 'Content-Type: application/json' \
    -d '{"workers":2,"rps":20,"ramp":"0s","accounting_enabled":true}' >/dev/null ||
    fail "cannot start a run (is one already running?)"
trap 'api POST /api/simulation/stop >/dev/null 2>&1 || true' EXIT

sleep "$RUN_SECONDS"

api POST /api/simulation/stop >/dev/null || fail "cannot stop the run"
trap - EXIT

report=$(api GET /api/metrics/snapshot) || fail "cannot read the metrics snapshot"
echo "$report"

accepted=$(counter accepted)
rejected=$(counter rejected)
timeouts=$(counter timeout)
errors=$(counter error)

[ "${accepted:-0}" -gt 0 ] || fail "no accepted logins"
pass "$accepted accepted logins"
[ "${rejected:-1}" -eq 0 ] || fail "$rejected rejected logins"
[ "${timeouts:-1}" -eq 0 ] || fail "$timeouts timeouts"
[ "${errors:-1}" -eq 0 ] || fail "$errors errors"
pass "no rejects, timeouts or errors"

rows=$(query "SELECT COUNT(*) FROM radacct WHERE radacctid > $last_id") || fail "cannot query $DB_CONTAINER"
[ "$rows" -gt 0 ] || fail "no new rows in radacct"
pass "$rows new rows in radacct"
