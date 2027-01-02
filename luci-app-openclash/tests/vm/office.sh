#!/bin/bash
# office.sh [--package <ipk>] [--jobs <n>] [--keep] [<operation>...]: does an operation change
# anything an existing office network has? (TXE-13741, README.md "The office network")
# Each operation of office/ops runs in its own container, on its own VM, between two snapshots and
# with long-lived traffic. Without names: every operation and every self-test. "selftests" names
# all self-tests, "operations" all others. --package: the package to test, default the release
# v0.48.002_p1. Exits 0 only if none failed; recorded known failures are counted apart, and one that
# is gone is a failure. Logs: $OCVM_DIR/office-runs/<time>/.
# --tests runs the tests of the check itself instead, without a VM.
set -uo pipefail
. "$(dirname "$0")/common-host.sh"
# the clients run beside the VM. What a VM writes to its disk counts too: with 512 MiB
# qemu was killed when the router's disk filled up, with 2 GiB it stood still for 2 s
OC_VM_ROOM=4096
PKG=$OCVM_DIR/dl/luci-app-openclash_0.48.002_p1_all.ipk JOBS=8 KEEP=0 OPS=()
list() { (cd "$VMD/office/ops" && ls ./*.sh | sed 's#^\./##; s#\.sh$##'); }
while [ $# -gt 0 ]; do
   case "$1" in
      --package) PKG=${2:-}; shift ;;
      --jobs) JOBS=${2:-}; shift ;;
      --keep) KEEP=1 ;;
      --list) for o in $(list); do echo "$o: $(sed -n '1s/^# //p' "$VMD/office/ops/$o.sh")"; done; exit 0 ;;
      --tests)
         rc=0
         for t in test_compare test_ops; do docker run --rm --label "$LABEL" -v "$SRC:/src:ro" "$IMAGE" python3 "/src/vm/office/$t.py" || rc=1; done
         exit "$rc" ;;
      selftests) mapfile -t -O "${#OPS[@]}" OPS < <(list | grep '^selftest-') ;;
      operations) mapfile -t -O "${#OPS[@]}" OPS < <(list | grep -v '^selftest-') ;;
      -*) sed -n '2,9s/^# //p' "$0"; exit 2 ;;
      *) [ -f "$VMD/office/ops/$1.sh" ] || { echo "no operation $1; --list prints them"; exit 2; }; OPS+=("$1") ;;
   esac
   shift
done
[ "${#OPS[@]}" -gt 0 ] || mapfile -t OPS < <(list)
[ -f "$PKG" ] && [[ "$JOBS" =~ ^[1-9][0-9]*$ ]] || { echo "no package '$PKG', or --jobs is not a number"; exit 2; }
[ -f "$OCVM_DIR/base/owrt-office.img" ] && docker image inspect "$IMAGE" >/dev/null 2>&1 || { echo "no setup: run office-up.sh first"; exit 1; }

ID=$(date -u +%Y%m%dT%H%M%SZ)-$$
RUN=$OCVM_DIR/office-runs/$ID
mkdir -p "$RUN"
cp "$PKG" "$RUN/package.ipk"
echo "package: $(basename "$PKG"), sha256 $(sha256sum < "$PKG" | cut -d' ' -f1)"
echo "logs: $RUN"

one() {
   local name=$OC_VM_PREFIX-$1 dir=/state/office-runs/$ID/$1 rc=0
   rmc "$name"
   vmc "$name" || { echo "VERDICT FAIL: no container" > "$RUN/$1.log"; return; }
   docker exec "$name" bash /src/vm/office/inside/one.sh "$1" "/state/office-runs/$ID/package.ipk" "$dir" > "$RUN/$1.log" 2>&1 || rc=$?
   # a run that ended without a verdict, or with one its exit status denies, has failed
   if [ "$rc" = 0 ] && ! grep -qE '^VERDICT (PASS|KNOWN)' "$RUN/$1.log"; then echo "VERDICT FAIL: it ended without a verdict" >> "$RUN/$1.log"; fi
   if [ "$rc" != 0 ] && ! grep -q '^VERDICT FAIL' "$RUN/$1.log"; then echo "VERDICT FAIL: one.sh exited $rc" >> "$RUN/$1.log"; fi
   [ "$KEEP" = 1 ] || { rmc "$name"; docker run --rm -v "$OCVM_DIR/work:/w" "$IMAGE" rm -rf "/w/$name"; }
}
n=0
for o in "${OPS[@]}"; do
   while [ "$(jobs -rp | wc -l)" -ge "$JOBS" ]; do wait -n; done
   one "$o" &
   n=$((n + 1)); [ "$n" -lt "$JOBS" ] && sleep 2
done
wait
fails=0
{
   for o in "${OPS[@]}"; do
      v=$(grep '^VERDICT FAIL' "$RUN/$o.log" | tail -1); v=${v:-$(grep -E '^VERDICT (PASS|KNOWN)' "$RUN/$o.log" | tail -1)}
      v=${v:-VERDICT FAIL: no result}
      echo "${v#VERDICT } [$o] $(sed -n '1s/^# //p' "$VMD/office/ops/$o.sh")"
      grep -E '^(CHANGED|MISSED|GONE|caught) ' "$RUN/$o.log" | awk -v o="$o" '{ if (NR <= 40) print "     " $0 } END { if (NR > 40) print "     ... " NR - 40 " more in " o ".log" }'
   done
} > "$RUN/summary.txt"
cat "$RUN/summary.txt"
fails=$(grep -c '^FAIL' "$RUN/summary.txt")
[ "$KEEP" = 1 ] && echo "kept: containers $OC_VM_PREFIX-<operation>"
echo "${#OPS[@]} operations, $fails failed, $(grep -c '^KNOWN' "$RUN/summary.txt") with known failures only"
[ "$fails" = 0 ]
