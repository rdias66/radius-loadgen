#!/bin/sh
set -eu

cd "$(dirname "$0")/.."

[ "$#" -gt 0 ] || {
    echo "usage: BENCH_ALLOW_RESET=1 sh bench/run.sh RPS [RPS...]" >&2
    exit 2
}
[ "${BENCH_ALLOW_RESET:-}" = "1" ] || {
    echo "Each step deletes radacct, radpostauth, the IP leases and radius.log in the target stack." >&2
    echo "Set BENCH_ALLOW_RESET=1 to run against a disposable stack." >&2
    exit 2
}

export MSYS_NO_PATHCONV=1

COMPOSE=${COMPOSE:-docker compose}
API_URL=${API_URL:-http://127.0.0.1:${API_PORT:-8080}}
RAMP=${RAMP:-10}
SESSION=${SESSION:-30}
SETTLE=${SETTLE:-5}
WINDOW=${WINDOW:-60}
WORKERS=${WORKERS:-50}
SAMPLE_EVERY=${SAMPLE_EVERY:-8}
OUT=${OUT:-bench/run.md.tmp}
CONTAINERS="radius-freeradius radius-postgres radius-pgbouncer radius-api"
EVENTS=/var/log/freeradius/events

tmp=$(mktemp -d)
trap 'api POST /api/simulation/stop >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
trap 'exit 130' INT TERM

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

api() {
    method=$1
    path=$2
    shift 2
    curl --silent --show-error --fail-with-body --max-time 120 -X "$method" "$@" "$API_URL$path"
}

in_service() {
    service=$1
    shift
    $COMPOSE exec -T "$service" sh -c "$1"
}

sql() {
    in_service postgres "psql -v ON_ERROR_STOP=1 -U \"\$POSTGRES_USER\" -d \"\$POSTGRES_DB\" -qtAF ' ' $1"
}

query() {
    sql "-c \"$1\""
}

field() {
    printf '%s' "$2" | sed -n "s/.*\"$1\":\([0-9.eE+-]*\).*/\1/p"
}

calc() {
    awk "BEGIN { printf \"${2:-%.1f}\", $1 }"
}

udp_errors() {
    in_service "$1" "awk '/^Udp:/ && \$2 ~ /^[0-9]/ { print \$4 \"/\" \$6 }' /proc/net/snmp"
}

log_count() {
    in_service freeradius "grep -c -i -- '$1' $EVENTS/radius.log || true"
}

wait_for_radius() {
    waited=0
    until in_service freeradius 'echo "Message-Authenticator = 0x00" | radclient -t 1 -r 1 127.0.0.1:1812 status "$RADIUS_HEALTH_SECRET"' >/dev/null 2>&1; do
        [ "$waited" -lt 60 ] || fail "FreeRADIUS not ready after restart"
        sleep 1
        waited=$((waited + 1))
    done
}

wait_until_stopped() {
    waited=0
    until api GET /api/simulation/status | grep -q '"state":"stopped"'; do
        [ "$waited" -lt 180 ] || fail "simulation did not stop"
        sleep 2
        waited=$((waited + 2))
    done
}

reset_stack() {
    api POST /api/simulation/stop >/dev/null 2>&1 || true
    wait_until_stopped
    $COMPOSE restart freeradius >/dev/null 2>&1
    wait_for_radius
    sql "-c 'TRUNCATE radacct, radpostauth RESTART IDENTITY' \
        -c \"UPDATE radippool SET expiry_time = 'epoch', username = '', callingstationid = '', calledstationid = '', nasipaddress = '', pool_key = ''\" \
        -c 'VACUUM FULL ANALYZE radippool' \
        -c 'CHECKPOINT'" >/dev/null
    in_service freeradius ": > $EVENTS/radius.log; : > $EVENTS/events.jsonl"
}

sample() {
    docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' $CONTAINERS | tr -d '%' >>"$tmp/cpu"
    query "SELECT COALESCE(wait_event_type || ':' || wait_event, 'on-CPU'), replace(state, ' ', '-') FROM pg_stat_activity WHERE datname = current_database() AND backend_type = 'client backend' AND pid <> pg_backend_pid()" >>"$tmp/waits"
    in_service freeradius "awk '/^Threads:/ { print \$2 }' /proc/1/status" >>"$tmp/threads"
}

environment() {
    dirty=
    [ -z "$(git status --porcelain --untracked-files=no)" ] || dirty=" (with uncommitted changes)"
    echo "## Environment"
    echo
    echo "- Commit: $(git rev-parse --short HEAD)$dirty"
    echo "- Date (UTC): $(date -u +%Y-%m-%d)"
    echo "- CPU: $(sed -n 's/^model name[^:]*: *//p' /proc/cpuinfo | head -n 1 | sed 's/ *$//'), $(grep -c '^processor' /proc/cpuinfo) logical CPUs"
    echo "- RAM: $(awk '/^MemTotal:/ { printf "%.1f GiB", $2 / 1048576 }' /proc/meminfo)"
    echo "- OS: $(uname -sr)"
    docker info --format '- Docker: {{.ServerVersion}} on {{.OperatingSystem}}, kernel {{.KernelVersion}}, {{.NCPU}} CPUs and {{.MemTotal}} bytes of memory'
    echo "- Container limits (NanoCpus, Memory; 0 is unlimited): $(docker inspect -f '{{.Name}}={{.HostConfig.NanoCpus}},{{.HostConfig.Memory}}' $CONTAINERS | tr -d '/' | tr '\n' ' ')"
    echo "- PostgreSQL: $(query "SELECT string_agg(name || '=' || current_setting(name), ', ') FROM pg_settings WHERE name IN ('server_version', 'max_connections', 'shared_buffers', 'work_mem', 'synchronous_commit', 'fsync', 'log_connections', 'log_min_duration_statement')")"
    echo "- pgBouncer: $(in_service pgbouncer "grep -E '^(pool_mode|max_client_conn|default_pool_size|min_pool_size|reserve_pool_size)' /etc/pgbouncer/pgbouncer.ini | tr -d ' ' | tr '\n' ' '")"
    echo "- FreeRADIUS: $(in_service freeradius "freeradius -v | sed -n '1s/.*Version \([0-9.]*\).*/\1/p'"), thread pool $(in_service freeradius "sed -n '/^thread pool/,/^}/p' /etc/freeradius/radiusd.conf | grep -E '^ *(start_servers|max_servers|max_spare_servers)' | tr -d ' ' | tr '\n' ' '"), max_requests $(in_service freeradius "sed -n 's/^max_requests *= *//p' /etc/freeradius/radiusd.conf"), SQL pool $(in_service freeradius "sed -n '/pool {/,/}/p' /etc/freeradius/mods-enabled/sql | grep -E '^ *(start|min|max) ' | tr -d ' ' | tr '\n' ' '")"
    echo "- IP pool: $(query 'SELECT count(*) FROM radippool') addresses, $(in_service freeradius "sed -n 's/^ *\(lease_duration = [0-9]*\).*/\1/p' /etc/freeradius/mods-enabled/sqlippool")"
    echo "- Subscribers: $(query "SELECT count(*) FROM radcheck WHERE username LIKE 'loaduser%'")"
    echo "- Load generator: api container, $WORKERS workers, ramp ${RAMP}s, session ${SESSION}s, no interim updates, max_in_flight 1000, log level info, bad_auth_rate 0, dup_mac_rate 0"
    echo "- Window: ${WINDOW}s, starting $((RAMP + SESSION + SETTLE))s after the start of the run"
    echo
}

step() {
    rps=$1
    echo "step $rps: resetting" >&2
    reset_stack
    : >"$tmp/cpu"
    : >"$tmp/waits"
    : >"$tmp/threads"
    radius_udp_before=$(udp_errors freeradius)
    api_udp_before=$(udp_errors api)

    api POST /api/simulation/start -H 'Content-Type: application/json' \
        -d "{\"workers\":$WORKERS,\"rps\":$rps,\"ramp\":\"${RAMP}s\",\"session_duration\":\"${SESSION}s\",\"interim_interval\":\"0s\",\"accounting_enabled\":true}" >/dev/null ||
        fail "cannot start a run"
    echo "step $rps: warming up" >&2
    sleep $((RAMP + SESSION + SETTLE))

    first=$(api GET /api/metrics/snapshot)
    first_acct=$(query 'SELECT count(*), count(acctstoptime) FROM radacct')
    echo "step $rps: measuring" >&2
    window_end=$(($(date +%s) + WINDOW + 1))
    while [ "$(date +%s)" -lt "$window_end" ]; do
        sample
        remaining=$((window_end - $(date +%s)))
        [ "$remaining" -le 0 ] || sleep $((remaining < SAMPLE_EVERY ? remaining : SAMPLE_EVERY))
    done
    last=$(api GET /api/metrics/snapshot)
    last_acct=$(query 'SELECT count(*), count(acctstoptime) FROM radacct')
    bouncer=$($COMPOSE logs --no-log-prefix --since "${WINDOW}s" pgbouncer 2>/dev/null | sed -n 's/.*LOG stats: //p')

    echo "step $rps: draining" >&2
    api POST /api/simulation/stop >/dev/null 2>&1 || true
    wait_until_stopped
    sleep 5
    final=$(api GET /api/metrics/snapshot)

    seconds=$(calc "$(field duration_seconds "$last") - $(field duration_seconds "$first")" '%.2f')
    for name in sent accepted rejected timeout error skipped; do
        eval "w_$name=$(($(field $name "$last") - $(field $name "$first")))"
        eval "t_$name=$(field $name "$final")"
    done
    starts=$(calc "(${last_acct% *} - ${first_acct% *}) / $seconds")
    stops=$(calc "(${last_acct#* } - ${first_acct#* }) / $seconds")
    rows=$(query 'SELECT count(*) FROM radacct')
    open=$(query 'SELECT count(*) FROM radacct WHERE acctstoptime IS NULL')
    poolfail=$(log_count 'IP Allocation FAILED')
    sqlfail=$(log_count 'No connections available')

    verdict=$(sh bench/verdict.sh target="$rps" seconds="$seconds" sent="$w_sent" skipped="$w_skipped" \
        rejected="$w_rejected" timeout="$w_timeout" errors="$w_error" poolfail="$poolfail" sqlfail="$sqlfail" \
        accepted_total="$t_accepted" acct_rows="$rows" acct_open="$open" starts="$starts" stops="$stops") || true

    {
        echo "### Target $rps logins/s: $verdict"
        echo
        echo "| window s | actual logins/s | sent | accepted | rejected | timeout | error | skipped | p50 ms | p95 ms | p99 ms | Acct Starts/s | Acct Stops/s |"
        echo "|---|---|---|---|---|---|---|---|---|---|---|---|---|"
        echo "| $seconds | $(calc "$w_sent / $seconds") | $w_sent | $w_accepted | $w_rejected | $w_timeout | $w_error | $w_skipped | $(calc "$(field latency_p50_ms "$last")") | $(calc "$(field latency_p95_ms "$last")") | $(calc "$(field latency_p99_ms "$last")") | $starts | $stops |"
        echo
        echo "- Whole run with ramp and drain: sent $t_sent, accepted $t_accepted, rejected $t_rejected, timeout $t_timeout, error $t_error, skipped $t_skipped"
        echo "- Accounting after drain: $rows radacct rows for $t_accepted accepted logins, $open without a Stop"
        echo "- radius.log: $poolfail IP allocation failures, $sqlfail 'No connections available'"
        echo "- CPU % of one core (mean/max): $(awk '{ s[$1] += $2; n[$1]++; if ($2 > m[$1]) m[$1] = $2 } END { for (c in s) printf "%s %.0f/%.0f; ", c, s[c] / n[c], m[c] }' "$tmp/cpu")"
        echo "- PostgreSQL client backends by wait and state, summed over $(wc -l <"$tmp/threads" | tr -d ' ') samples: $(sort "$tmp/waits" | uniq -c | sort -rn | awk '{ printf "%s %s=%d; ", $2, $3, $1 }')"
        echo "- FreeRADIUS threads: $(sort -n "$tmp/threads" | sed -n '1p;$p' | tr '\n' ' ')(min max)"
        echo "- UDP InErrors/RcvbufErrors before and after: freeradius $radius_udp_before to $(udp_errors freeradius), api $api_udp_before to $(udp_errors api)"
        echo "- pgBouncer stats lines in the window:"
        printf '%s\n' "$bouncer" | sed 's/^/    - /'
        echo "- radius.log warnings and errors, grouped:"
        in_service freeradius "grep -E ': (Error|Warning):' $EVENTS/radius.log | sed 's/^.*: \(Error\|Warning\):/\1:/; s/[0-9][0-9]*/N/g' | sort | uniq -c | sort -rn | head -n 8" | sed 's/^/    - /'
        echo
    } >>"$OUT"
    echo "step $rps: $verdict" >&2
}

api GET /health >/dev/null || fail "API not ready at $API_URL; start the stack with the loadgen profile"
[ -s "$OUT" ] || environment >"$OUT"
for target in "$@"; do
    step "$target"
done
echo "results in $OUT" >&2
