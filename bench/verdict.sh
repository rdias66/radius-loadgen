#!/bin/sh
set -eu

printf '%s\n' "$@" | awk -F= '
    { v[$1] = $2 + 0 }
    function reject(reason) { reasons = reasons (reasons == "" ? "" : ", ") reason }
    function abs(x) { return x < 0 ? -x : x }
    END {
        min_window_s = 60
        rate_tolerance = 0.05
        max_failure_ratio = 0.001

        if (v["seconds"] < min_window_s) reject("window shorter than " min_window_s " s")
        actual = v["seconds"] > 0 ? v["sent"] / v["seconds"] : 0
        if (abs(actual - v["target"]) > v["target"] * rate_tolerance) reject("actual rate off target by over 5%")
        attempts = v["sent"] + v["skipped"]
        failures = v["skipped"] + v["rejected"] + v["timeout"] + v["errors"]
        if (attempts == 0 || failures >= attempts * max_failure_ratio) reject("failures at or over 0.1%")
        if (v["poolfail"] > 0) reject("IP pool allocation failed")
        if (v["sqlfail"] > 0) reject("SQL connections unavailable")
        allowed = v["accepted_total"] * max_failure_ratio
        if (abs(v["accepted_total"] - v["acct_rows"]) > allowed || v["acct_open"] > allowed) reject("accounting fell behind")

        if (abs(v["starts"] - v["target"]) > v["target"] * rate_tolerance) reject("Acct Starts off target by over 5%")
        if (abs(v["stops"] - v["target"]) > v["target"] * rate_tolerance) reject("Acct Stops off target by over 5%")
        if (reasons == "") print "PASS"
        else { print "FAIL: " reasons; exit 1 }
    }'
