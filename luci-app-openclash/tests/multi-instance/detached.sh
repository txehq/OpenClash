#!/bin/sh
# detached.sh <out> <cmd...>: run cmd outside the ssh session (a firewall reload drops it);
# <out>.done appears when it finished
out=$1; shift
rm -f "$out" "$out.done"
setsid sh -c '"$@" > "$0" 2>&1; touch "$0.done"' "$out" "$@" < /dev/null > /dev/null 2>&1 &
