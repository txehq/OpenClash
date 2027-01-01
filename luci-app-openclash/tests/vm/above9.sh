#!/bin/bash
# above9.sh <package.ipk> [part...]: the VM tests of instance numbers above 9 (TXE-13739), next to
# run.sh, on the setup of up.sh. Three test containers in parallel (inside/suite.sh): above9,
# stock, p1. above9 runs seven cores, so its VM gets 2 GiB. Exits 0 only if every check passed.
set -uo pipefail
. "$(dirname "$0")/common-host.sh"
[ $# -ge 1 ] && [ -f "$1" ] || { echo "usage: above9.sh <package.ipk> [above9|stock|p1...]"; exit 2; }
[ -f "$OCVM_DIR/base/owrt-stock.img" ] && docker image inspect "$IMAGE" >/dev/null 2>&1 || { echo "no setup: run up.sh first"; exit 1; }
RUN=$OCVM_DIR/runs/$(date -u +%Y%m%dT%H%M%SZ)-above9
mkdir -p "$RUN"
NAME=$(basename "$1"); cp "$1" "$RUN/$NAME"; shift
PARTS=${*:-above9 stock p1}
echo "package: $NAME, sha256 $(sha256sum < "$RUN/$NAME" | cut -d' ' -f1); logs: $RUN"
declare -A EXPECT=(
   [above9]="hot-install a01_default_limit a02_mixed a03_numbers a04_luci clients-of-seven a05_refusals a06_settings a07_never_catch_all a10_fw4_reload a11_excl_race a12_stop_mid_reload a13_services a14_dnsmasq clients-after-refusals a08_remove_two clients-without-2 reinstall a09_firewall clients-after-reinstall reboot clients-after-reboot"
   [stock]="hot-install stock-unchanged default-limit reinstall reboot clients"
   [p1]="hot-install p1-clients p1-unchanged clients-after-hot reinstall p1-restored clients-after-reinstall reboot a13_services p1-marks clients-after-reboot"
)
declare -A PID
for p in $PARTS; do
   c=$OC_VM_PREFIX-$p
   docker rm -f "$c" >/dev/null 2>&1
   ([ "$p" = above9 ] && OC_VM_MEM=2048 OC_VM_CPUS=4; vmc "$c") || { echo "could not start $c"; exit 1; }
   docker exec "$c" bash /src/vm/inside/suite.sh "$p" "/state/runs/$(basename "$RUN")/$NAME" > "$RUN/$p.log" 2>&1 & PID[$p]=$!
done
declare -A RC
for p in $PARTS; do wait "${PID[$p]}"; RC[$p]=$?; done
for p in $PARTS; do
   [ "${RC[$p]}" = 0 ] || echo "FAIL [$p] part exited ${RC[$p]}"
   grep '^RESULT FAIL boot' "$RUN/$p.log"
   for e in ${EXPECT[$p]}; do
      # a check that reports twice (two hot installs, a09 after reinstall and reboot) passes only if it never failed
      l=$(grep -E "^RESULT FAIL $e:" "$RUN/$p.log" | head -1); [ -n "$l" ] || l=$(grep -E "^RESULT PASS $e:" "$RUN/$p.log" | tail -1)
      case "$l" in
         "RESULT PASS"*) echo "PASS [$p] ${l#RESULT PASS }" ;;
         "RESULT FAIL"*) echo "FAIL [$p] ${l#RESULT FAIL }" ;;
         *) echo "FAIL [$p] $e: did not report" ;;
      esac
   done
   [ "${KEEP:-0}" = 1 ] || docker rm -f "$OC_VM_PREFIX-$p" >/dev/null
done | tee "$RUN/summary.txt"
grep -qE '^(RESULT )?FAIL' "$RUN/summary.txt" && { echo "ABOVE9 FAIL"; exit 1; }
echo "ABOVE9 PASS"
