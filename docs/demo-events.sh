#!/bin/sh
tail -n 0 -F /events/events.jsonl 2>/dev/null | jq -r --unbuffered '
  def pad(n): (. + " " * n)[:n];
  { "auth accept": {color: "32", label: "login ok"},
    "auth reject": {color: "31", label: "login rejected"},
    "acct start":  {color: "36", label: "session start"},
    "acct stop":   {color: "33", label: "session stop"} } as $login_and_session_kinds
  | $login_and_session_kinds["\(.type) \(.result)"] as $kind
  | select($kind and .user != "healthcheck")
  | "\(.ts[11:23])  \u001b[\($kind.color)m\($kind.label | pad(16))\u001b[0m\(.user | pad(15))\(.mac | pad(20))\(.framed_ip)"'
