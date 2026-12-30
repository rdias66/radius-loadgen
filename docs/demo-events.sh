#!/bin/sh
# Top half of docs/demo.gif: follows the server's events.jsonl as a table.
# IP pool events are left out, because each one repeats a login or session event.
tail -n 0 -F /events/events.jsonl 2>/dev/null | jq -r --unbuffered '
  def pad(n): (. + " " * n)[:n];
  { "auth accept": ["32", "login ok"],
    "auth reject": ["31", "login rejected"],
    "acct start":  ["36", "session start"],
    "acct stop":   ["33", "session stop"] } as $kinds
  | $kinds["\(.type) \(.result)"] as $kind
  | select($kind and .user != "healthcheck")
  | "\(.ts[11:23])  \u001b[\($kind[0])m\($kind[1] | pad(16))\u001b[0m\(.user | pad(15))\(.mac | pad(20))\(.framed_ip)"'
