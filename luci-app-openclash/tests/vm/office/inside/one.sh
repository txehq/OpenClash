#!/bin/bash
# one.sh <operation> <package> <out dir>: run one operation of ../ops between two snapshots
# (TXE-13741), on a fresh copy of the office image, with the long-lived traffic running. Ends with
# a VERDICT line of compare.py, or "VERDICT FAIL" when it could not get that far.
set -uo pipefail
. /src/vm/office/inside/lib.sh
NAME=$1 PACKAGE=$2 OUT=$3
RELEASE=/state/dl/luci-app-openclash_0.48.002_p1_all.ipk
STOCK=/state/dl/luci-app-openclash_0.48.002_all.ipk
IMG=/work/vm.img
# seconds of traffic after the operation: OpenClash's watchdog acts every 60 s, and what it does
# because of the operation has to be seen
SETTLE=65; case "$NAME" in selftest-*) SETTLE=20 ;; esac
give_up() { echo "VERDICT FAIL: $*"; exit 1; }
mkdir -p "$OUT/probes"
for f in allow want known proves proof away reported; do : > "$OUT/$f"; done
prepare() { :; }
. "$OFF/ops/$NAME.sh" || give_up "no operation $NAME"
declare -F op >/dev/null || give_up "$NAME has no op"
[ -s "$OUT/proves" ] || { [[ "$NAME" == selftest-* ]] && [ -s "$OUT/want" ]; } ||
   give_up "refused: $NAME does not say how it proves that it happened (proves ..., ../README.md)"
[ ! -s "$OUT/want" ] || [[ "$NAME" == selftest-* ]] || give_up "refused: only a self-test may want changes"
# run <function>: under "set -e", so that no command in it can fail unnoticed
run() { ( set -e; "$1" ); }

echo "== $NAME: the office, freshly booted"
office_net_up || give_up "no office network"
cp --sparse=always /state/base/owrt-office.img "$IMG"
boot "$IMG" || give_up "the router did not boot"
{ office_ready 240 && core_ready 1; } || give_up "the office did not come up"
echo "== prepare"
run prepare; rc=$?; [ "$rc" = 0 ] || give_up "prepare failed (rc=$rc)"
for f in proof away reported; do : > "$OUT/$f"; done   # the proofs of prepare are not the operation's
office_ready 120 || give_up "the office does not work after prepare"
sleep 15

# the office must compare equal to itself before anything is done to it
echo "== before"
snapshot.sh "$OUT/calm"; snapshot.sh "$OUT/before"
sockets.py "$OUT/before" & watcher=$!
mkdir -p "$OUT/steady"; ln -sfn ../calm "$OUT/steady/before"; ln -sfn ../before "$OUT/steady/after"
compare.py "$OUT/steady" --steady > "$OUT/steady.txt" || { cat "$OUT/steady.txt"; give_up "two snapshots before the operation differ, or the office does not work"; }

for c in laptop printer lab; do
   setsid ip netns exec $c python3 "$OFF/inside/probes.py" $c "$OUT/probes/$c.json" > "$OUT/probes/$c.log" 2>&1 < /dev/null &
done
for c in laptop printer lab; do
   for i in $(seq 1 60); do [ -f "$OUT/probes/$c.json.started" ] && break; sleep 0.5; done
   [ -f "$OUT/probes/$c.json.started" ] || { cat "$OUT/probes/$c.log"; give_up "the traffic of $c did not start"; }
done
sleep 15
wait "$watcher" || give_up "the UDP sockets could not be watched"

echo "== operation"
t0=$(mono)
run op; rc=$?
t1=$(mono)
echo "operation took $(awk "BEGIN { printf \"%.1f\", $t1 - $t0 }") s, rc=$rc"
sleep "$SETTLE"
t2=$(mono)
echo "{\"op\": $t0, \"done\": $t1, \"settled\": $t2, \"rc\": $rc}" > "$OUT/marks"
sleep 2
for c in laptop printer lab; do touch "$OUT/probes/$c.json.stop"; done
for i in $(seq 1 40); do [ "$(ls "$OUT"/probes/*.json 2>/dev/null | wc -l)" = 3 ] && break; sleep 0.5; done

echo "== after"
snapshot.sh "$OUT/after"
sockets.py "$OUT/after" || echo "sockets.py failed"
vm "logread" > "$OUT/logread.txt" 2>/dev/null
cp "$IMG.console" "$OUT/console.txt" 2>/dev/null
grep -a "Kernel panic" "$OUT/console.txt" | sed 's/^/console: /'
vm "tail -n 400 /tmp/openclash*.log" > "$OUT/openclash.txt" 2>/dev/null
compare.py "$OUT"
