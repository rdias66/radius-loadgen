#!/bin/sh
# =============================================================
# events.sh — Acceptance test for the RADIUS event output
#
# Sends one of each event (accept, bad password, unknown user,
# duplicate MAC, Acct-Start, Acct-Stop) and checks that FreeRADIUS
# wrote them to both outputs on the events volume:
#   radius.log    — stock text lines (Auth: / Info: pool lines)
#   events.jsonl  — structured feed, one JSON object per line
#
# Run from inside the radtest-tool container (events volume mounted
# read-only at /events, as a log reader would mount it):
#   docker compose --profile testing exec radtest-tool sh /tests/events.sh
#
# Pool exhaustion is not covered here: it needs the pool drained.
# =============================================================

HOST=${RADIUS_HOST:-freeradius}
AUTH_PORT=${RADIUS_AUTH_PORT:-1812}
ACCT_PORT=${RADIUS_ACCT_PORT:-1813}
SECRET=${RADIUS_SECRET:-localtesting123}
USER=${TEST_USER:-testuser}
PASS=${TEST_PASS:-testpass}
EVENTS_DIR=${EVENTS_DIR:-/events}

JSONL="$EVENTS_DIR/events.jsonl"
LOG="$EVENTS_DIR/radius.log"

TMPDIR=$(mktemp -d)
trap 'rm -rf "$TMPDIR"' EXIT

fail() {
    echo "FAIL: $*"
    exit 1
}

pass() {
    echo "PASS: $*"
}

[ -r "$JSONL" ] || fail "$JSONL not readable (is the events volume mounted?)"
[ -r "$LOG" ] || fail "$LOG not readable (is the events volume mounted?)"

JSONL_START=$(wc -l < "$JSONL")
LOG_START=$(wc -l < "$LOG")

# Per-run identities so repeated runs never collide on MAC or session.
SUFFIX=$(printf '%04X' $(( $(date +%s) % 65536 )))
HI=${SUFFIX%??}
LO=${SUFFIX#??}
MAC="02:EE:00:00:$HI:$LO"
DUP_MAC="02:EE:00:01:$HI:$LO"
SESSION="evt-$SUFFIX"
GHOST="ghost-$SUFFIX"
GHOST_SESSION="evt-ghost-$SUFFIX"
BAD_PASS="wrong-$SUFFIX"
# The quote checks that user-controlled values are JSON-escaped.
UNKNOWN="evt\"unknown-$SUFFIX"

# radclient_str VALUE — escape a value for a radclient attribute list.
radclient_str() {
    printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

# auth USER PASSWORD MAC — send one Access-Request, print the reply.
auth() {
    printf 'User-Name = "%s"\nUser-Password = "%s"\nCalling-Station-Id = "%s"\nNAS-IP-Address = 10.255.0.1\nNAS-Port = 7\nMessage-Authenticator = 0x00\n' \
        "$(radclient_str "$1")" "$(radclient_str "$2")" "$3" |
        radclient -x "$HOST:$AUTH_PORT" auth "$SECRET" 2>&1
}

# acct STATUS USER MAC SESSION [FRAMED_IP] — send one Accounting-Request.
acct() {
    {
        printf 'Acct-Status-Type = %s\nUser-Name = "%s"\nCalling-Station-Id = "%s"\nAcct-Session-Id = "%s"\nNAS-IP-Address = 10.255.0.1\nNAS-Port = 7\n' \
            "$1" "$(radclient_str "$2")" "$3" "$4"
        [ -n "$5" ] && printf 'Framed-IP-Address = %s\n' "$5"
        [ "$1" = Stop ] && printf 'Acct-Session-Time = 5\nAcct-Input-Octets = 100\nAcct-Output-Octets = 200\nAcct-Terminate-Cause = User-Request\n'
    } | radclient -x "$HOST:$ACCT_PORT" acct "$SECRET" 2>&1
}

echo "=== Sending events (run $SUFFIX) ==="

out=$(auth "$USER" "$PASS" "$MAC")
echo "$out" | grep -q "Access-Accept" || fail "accept: no Access-Accept: $out"
IP=$(echo "$out" | sed -n 's/.*Framed-IP-Address = \([0-9.]*\).*/\1/p' | head -1)
[ -n "$IP" ] || fail "accept: no Framed-IP-Address in reply: $out"
acct Start "$USER" "$MAC" "$SESSION" "$IP" > /dev/null || fail "Acct-Start not answered"
acct Stop "$USER" "$MAC" "$SESSION" "$IP" > /dev/null || fail "Acct-Stop not answered"

auth "$USER" "$BAD_PASS" "$MAC" | grep -q "Access-Reject" || fail "bad password: no Access-Reject"
auth "$UNKNOWN" "$PASS" "$MAC" | grep -q "Access-Reject" || fail "unknown user: no Access-Reject"

acct Start "$GHOST" "$DUP_MAC" "$GHOST_SESSION" > /dev/null || fail "ghost Acct-Start not answered"
auth "$USER" "$PASS" "$DUP_MAC" | grep -q "Access-Reject" || fail "duplicate MAC: no Access-Reject"
acct Stop "$GHOST" "$DUP_MAC" "$GHOST_SESSION" > /dev/null || fail "ghost Acct-Stop not answered"

tail -n +"$((JSONL_START + 1))" "$JSONL" > "$TMPDIR/new.jsonl"
tail -n +"$((LOG_START + 1))" "$LOG" > "$TMPDIR/new.log"

echo ""
echo "=== events.jsonl ==="

n=0
while IFS= read -r line; do
    n=$((n + 1))
    echo "$line" | jq -e 'type == "object"' > /dev/null 2>&1 || fail "line is not a JSON object: $line"
done < "$TMPDIR/new.jsonl"
[ "$n" -gt 0 ] || fail "no new lines in $JSONL"
pass "$n new lines, all valid JSON objects"

# expect DESCRIPTION JQ_FILTER — at least one new event matches the filter.
expect() {
    count=$(jq -c --arg user "$USER" --arg unknown "$UNKNOWN" --arg ghost "$GHOST" \
        --arg mac "$MAC" --arg dup "$DUP_MAC" --arg ip "$IP" --arg session "$SESSION" \
        "select($2)" "$TMPDIR/new.jsonl" | wc -l)
    [ "$count" -ge 1 ] || fail "$1"
    pass "$1"
}

bad=$(jq -c 'select(.v != 1 or (.ts | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\\.[0-9]+)?Z$") | not) or (.server | length == 0) or (.type | length == 0) or (.result | length == 0))' "$TMPDIR/new.jsonl")
[ -z "$bad" ] || fail "events with bad envelope: $bad"
pass "every event has v, ts (RFC 3339 UTC), server, type, result"

expect "auth accept with framed_ip" \
    '.type == "auth" and .result == "accept" and .user == $user and .mac == $mac and .framed_ip == $ip and .reason == "" and .acct == null'
expect "pool allocated" \
    '.type == "pool" and .result == "allocated" and .mac == $mac and .framed_ip == $ip'
expect "acct start echoes framed_ip" \
    '.type == "acct" and .result == "start" and .user == $user and .session_id == $session and .framed_ip == $ip'
expect "acct stop with counters" \
    '.type == "acct" and .result == "stop" and .session_id == $session and .framed_ip == $ip and .acct.session_time_s == 5 and .acct.input_octets == 100 and .acct.output_octets == 200 and .acct.terminate_cause == "User-Request"'
expect "pool released" \
    '.type == "pool" and .result == "released" and .mac == $mac and .framed_ip == $ip'
expect "auth reject: bad password, with reason" \
    '.type == "auth" and .result == "reject" and .user == $user and .mac == $mac and (.reason | test("password"))'
expect "auth reject: unknown user (escaped), with reason" \
    '.type == "auth" and .result == "reject" and .user == $unknown and (.reason | length > 0)'
expect "auth reject: duplicate MAC, with reason" \
    '.type == "auth" and .result == "reject" and .user == $user and .mac == $dup and (.reason | startswith("Duplicate MAC "))'

[ -z "$(jq -c 'select(.result == "interim")' "$TMPDIR/new.jsonl")" ] || fail "interim events present"
pass "no interim events"

echo ""
echo "=== radius.log ==="

# expect_log DESCRIPTION PATTERN — at least one new line matches.
expect_log() {
    grep -q -- "$2" "$TMPDIR/new.log" || fail "$1"
    pass "$1"
}

expect_log "Login OK line" "Login OK: \[$USER"
expect_log "bad password Login incorrect line" "Login incorrect (.*password.*): \[$USER"
expect_log "unknown user Login incorrect line" "Login incorrect (User not found): \[evt\"unknown-$SUFFIX"
[ "$(grep -c "unknown-$SUFFIX" "$TMPDIR/new.log")" -eq 1 ] || fail "unknown user logged more than once"
pass "unknown user logged once"
expect_log "duplicate MAC line" "Duplicate MAC $DUP_MAC"
expect_log "Allocated IP line" "Allocated IP $IP .*cli $MAC"
expect_log "Released IP line" "Released IP $IP .*cli $MAC"

echo ""
echo "=== no passwords ==="

for p in "$PASS" "$BAD_PASS"; do
    ! grep -qF -- "$p" "$TMPDIR/new.jsonl" || fail "password found in events.jsonl"
    ! grep -qF -- "$p" "$TMPDIR/new.log" || fail "password found in radius.log"
done
pass "no passwords in either output"

echo ""
echo "All event output tests passed (pool exhaustion is not covered)."
