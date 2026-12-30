#!/bin/sh
[ -f /tmp/started_tenths ] || exit 0
if [ /tmp/ended_tenths -nt /tmp/started_tenths ]; then
  label='finished in' now_tenths=$(cat /tmp/ended_tenths)
else
  label=running now_tenths=$(date +%s%1N)
fi
elapsed_tenths=$((now_tenths - $(cat /tmp/started_tenths)))
echo "$label $((elapsed_tenths / 10)).$((elapsed_tenths % 10)) s"
