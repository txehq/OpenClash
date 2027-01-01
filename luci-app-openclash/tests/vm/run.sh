#!/bin/bash
# run.sh [--keep] <package.ipk>: every VM test of an OpenClash package (TXE-12963), on fresh
# copies of the stock image that up.sh built. Three test containers, one VM each, run in parallel,
# next to the apk-tools 3 check:
#   a  release: version-scheme.sh and updater-source.sh on stock (updater-source must be red),
#      multi-instance/host/rollout.sh (hot install over stock, continuity of instance 1, LuCI
#      Save & Apply, fw4 reload), both release tests green on the package, the two bundled
#      dashboards (index page and every asset it references return 200)
#   b  hot install over stock, multi-instance/setup.sh and run.sh (t01-t17)
#   c  hot install over stock, multi-instance/run-catchall.sh (c01-c06)
#   apk  version-scheme.sh against the package's updater in alpine:edge (apk-tools 3)
# Exits 0 only if every expected check reports PASS: a FAIL, a check that did not report (a part
# that stopped, a test skipped) or a part that exited non-zero fails the run. The logs are in
# $OCVM_DIR/runs/<time>/. --keep leaves the containers running, container a with the core's
# dashboard port on 127.0.0.1 of this host (printed), for a check in a browser.
set -uo pipefail
. "$(dirname "$0")/common-host.sh"
KEEP=0
[ "${1:-}" = --keep ] && { KEEP=1; shift; }
[ $# = 1 ] && [ -f "$1" ] || { echo "usage: run.sh [--keep] <package.ipk>"; exit 2; }
[ -f "$OCVM_DIR/base/owrt-stock.img" ] && docker image inspect "$IMAGE" >/dev/null 2>&1 || { echo "no setup: run up.sh first"; exit 1; }

RUN=$OCVM_DIR/runs/$(date -u +%Y%m%dT%H%M%SZ)
mkdir -p "$RUN"
NAME=$(basename "$1")
cp "$1" "$RUN/$NAME"
SUM=$(sha256sum < "$1" | cut -d' ' -f1)
[ "$(sha256sum < "$RUN/$NAME" | cut -d' ' -f1)" = "$SUM" ] || { echo "copy differs"; exit 1; }
echo "package: $NAME, $(stat -c %s "$1") bytes, sha256 $SUM"
echo "logs: $RUN"
PKG=/state/runs/$(basename "$RUN")/$NAME

for p in a b c; do rmc "$OC_VM_PREFIX-$p"; done
vmc "$OC_VM_PREFIX-a" -p 127.0.0.1::19090 && vmc "$OC_VM_PREFIX-b" && vmc "$OC_VM_PREFIX-c" || { echo "could not start the test containers"; exit 1; }
start=$(date +%s)
docker exec "$OC_VM_PREFIX-a" bash /src/vm/inside/suite.sh release "$PKG" > "$RUN/a-release.log" 2>&1 & pa=$!
docker exec "$OC_VM_PREFIX-b" bash /src/vm/inside/suite.sh suite "$PKG" > "$RUN/b-suite.log" 2>&1 & pb=$!
docker exec "$OC_VM_PREFIX-c" bash /src/vm/inside/suite.sh catchall "$PKG" > "$RUN/c-catchall.log" 2>&1 & pc=$!
docker run --rm --label "$LABEL" -v "$SRC:/src:ro" -v "$RUN:/run:ro" "$APK_IMAGE" sh -c '
   tar -xzOf "/run/$1" ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_update.sh > /tmp/u.sh || exit 1
   echo "apk: $(apk --version)"
   UPDATE_SH=/tmp/u.sh sh /src/release/version-scheme.sh; rc=$?
   echo "rc=$rc"' sh "$NAME" > "$RUN/apk.log" 2>&1
rapk=$?
out=$(cat "$RUN/apk.log")
if [ "$rapk" = 0 ] && grep -q '^rc=0$' <<< "$out" && [ "$(grep -c '^apk version -t ' <<< "$out")" -ge 7 ] && ! grep -q '^FAIL' <<< "$out"; then
   echo "RESULT PASS apk-version-scheme: $(grep -c ' want ' <<< "$out") comparisons ($(grep -c '^apk version -t ' <<< "$out") by apk version -t), 0 FAIL, $(grep '^apk:' <<< "$out")" >> "$RUN/apk.log"
else
   echo "RESULT FAIL apk-version-scheme: rc=$rapk, $(grep -c '^FAIL' <<< "$out") FAIL" >> "$RUN/apk.log"
fi
wait $pa; ra=$?; wait $pb; rb=$?; wait $pc; rc=$?
echo "parts done in $(( $(date +%s) - start )) s: a=$ra b=$rb c=$rc apk=$rapk"

EXPECT="a-release:boot a-release:stock-version-scheme-reported a-release:stock-updater-source-red a-release:rollout
a-release:installed-version a-release:version-scheme a-release:updater-source a-release:server-names a-release:plain-profile a-release:dashboard-metacubexd
a-release:dashboard-zashboard b-suite:hot-install b-suite:multi-instance c-catchall:hot-install c-catchall:run-catchall
a-release:one-line-fields apk:apk-version-scheme"
fails=0
{
   for e in $EXPECT; do
      log=${e%%:*} name=${e#*:}
      # boot reports only on failure; its check is that the part's later results exist
      [ "$name" = boot ] && { grep -q '^RESULT FAIL boot' "$RUN/$log.log" && { grep '^RESULT FAIL boot' "$RUN/$log.log"; fails=$((fails + 1)); }; continue; }
      l=$(grep -E "^RESULT (PASS|FAIL) $name:" "$RUN/$log.log" | tail -1)
      case "$l" in
         "RESULT PASS"*) echo "PASS [$log] ${l#RESULT PASS }" ;;
         "RESULT FAIL"*) echo "FAIL [$log] ${l#RESULT FAIL }"; fails=$((fails + 1)) ;;
         *) echo "FAIL [$log] $name: did not report"; fails=$((fails + 1)) ;;
      esac
   done
   for p in "a-release:$ra" "b-suite:$rb" "c-catchall:$rc"; do
      [ "${p#*:}" = 0 ] || { echo "FAIL [${p%:*}] part exited ${p#*:}"; fails=$((fails + 1)); }
   done
   echo "package $NAME sha256 $SUM: $(( $(echo $EXPECT | wc -w) - 1 )) checks, $fails failed"
} | tee "$RUN/summary.txt"
fails=$(grep -c '^FAIL' "$RUN/summary.txt")

if [ "$KEEP" = 1 ]; then
   echo "kept: containers $OC_VM_PREFIX-a $OC_VM_PREFIX-b $OC_VM_PREFIX-c; dashboards of a on http://$(docker port "$OC_VM_PREFIX-a" 19090)/ui/<name>/"
else
   for p in a b c; do rmc "$OC_VM_PREFIX-$p"; done
fi
[ "$fails" = 0 ] && echo "RUN PASS" || { echo "RUN FAIL"; exit 1; }
