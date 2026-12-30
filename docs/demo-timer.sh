#!/bin/sh
# Status line of docs/demo.gif: real seconds since the command started.
# The shell in docs/demo-tmux.sh writes both files, in tenths of a second.
[ -f /tmp/started ] || exit 0
if [ /tmp/ended -nt /tmp/started ]; then
  label='finished in' now=$(cat /tmp/ended)
else
  label=running now=$(date +%s%1N)
fi
tenths=$((now - $(cat /tmp/started)))
echo "$label $((tenths / 10)).$((tenths % 10)) s"
