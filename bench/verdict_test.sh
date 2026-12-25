#!/bin/sh
set -u

here=$(dirname "$0")
failed=0

good="target=100 seconds=60 sent=6000 skipped=0 rejected=0 timeout=0 errors=0 poolfail=0 sqlfail=0 accepted_total=9000 acct_rows=9000 acct_open=0 starts=100 stops=100"

check() {
    name=$1
    want=$2
    override=$3
    got=$(sh "$here/verdict.sh" $good $override)
    case $got in
    $want) echo "PASS: $name" ;;
    *)
        echo "FAIL: $name: got '$got', want '$want'"
        failed=1
        ;;
    esac
}

check "a clean step is sustained" "PASS" ""
check "a window under 60 s is rejected" "FAIL*window*" "seconds=59.4 sent=5940"
check "actual rate 4.9% low still passes" "PASS" "sent=5706"
check "actual rate over 5% low fails" "FAIL*rate*" "sent=5694"
check "actual rate over 5% high fails" "FAIL*rate*" "sent=6306"
check "failures just under 0.1% pass" "PASS" "timeout=5"
check "failures at 0.1% fail" "FAIL*failures*" "timeout=6"
check "rejects count as failures" "FAIL*failures*" "rejected=6"
check "errors count as failures" "FAIL*failures*" "errors=6"
check "skipped requests count as failures" "FAIL*failures*" "skipped=7"
check "pool allocation failure fails" "FAIL*pool*" "poolfail=1"
check "SQL connection failure fails" "FAIL*SQL*" "sqlfail=1"
check "missing accounting rows fail" "FAIL*accounting*" "acct_rows=8990"
check "extra accounting rows fail" "FAIL*accounting*" "acct_rows=9010"
check "sessions never stopped fail" "FAIL*accounting*" "acct_open=10"
check "Acct Starts behind the target fail" "FAIL*Starts*" "starts=94"
check "Acct Stops behind the target fail" "FAIL*Stops*" "stops=94"
check "Acct rates within 5% of the target pass" "PASS" "starts=96 stops=104"
check "a step with no traffic fails" "FAIL*" "sent=0 accepted_total=0 acct_rows=0"

exit "$failed"
