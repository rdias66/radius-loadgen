#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1

COMPOSE=${COMPOSE:-docker compose}
LOG=/var/log/freeradius/events/radius.log

log_lines() {
    $COMPOSE exec -T freeradius sh -c "grep -v healthcheck $LOG || true"
}

RADIUS_SECRET=$($COMPOSE exec -T freeradius printenv RADIUS_SECRET)
export RADIUS_SECRET
published=$($COMPOSE port --protocol udp freeradius 1812)

for variant in valid corrupted missing; do
    before=$(log_lines | wc -l)
    result=$(go run ./bench/msgauth --port "${published##*:}" --variant "$variant")
    printf '%s\n' "$result"
    sleep 1
    echo "new radius.log lines:"
    log_lines | tail -n "+$((before + 1))" | sed 's/^/    /'
    if [ "$variant" = valid ]; then
        case $result in
        *reply=Access-Accept*) ;;
        *)
            echo "FAIL: the control request was not accepted" >&2
            exit 1
            ;;
        esac
    fi
done
