#!/bin/bash
# suite.sh <part> <package>: one part of run.sh, in its own test container on a fresh copy of the
# stock image (TXE-12963). Prints "RESULT PASS|FAIL <name>: <detail>" per check; run.sh fails a
# check that is missing, so a part that stops early fails every check it did not reach.
#   release   release tests on stock (updater-source.sh must be red), rollout.sh (hot install
#             over stock and continuity), release tests on the package, the bundled dashboards
#   suite     hot install over stock, then multi-instance/setup.sh and run.sh
#   catchall  hot install over stock, then multi-instance/run-catchall.sh
set -uo pipefail
. /src/vm/inside/common.sh
PART=$1 PKG=$2
IMG=/work/vm.img
result() { echo "RESULT $1 $2: $3"; }
count() { grep -c "$1" <<< "$2"; }
# step <check> <name> <seconds> <cmd>: vmrun into $OUT and print it; a step that does not finish
# in time fails <check> and stops the part, so that no later step overlaps it on the VM
step() {
   local rc
   OUT=$(vmrun "$2" "$3" "$4"); rc=$?
   echo "$OUT"
   [ "$rc" = 124 ] && { result FAIL "$1" "timed out after $3 s: $4; the part stops here"; exit 1; }
   return 0
}
WANT_VER=$(tar -xzOf "$PKG" ./control.tar.gz | tar -xzO ./control | sed -n 's/^Version: //p')

prep() {
   echo "== $PART: fresh stock VM"
   net_up
   cp --sparse=always /state/base/owrt-stock.img "$IMG"
   boot "$IMG" || { result FAIL boot "the VM did not come up"; exit 1; }
   push_tests || { result FAIL boot "the tests could not be copied to the VM"; exit 1; }
   for i in $(seq 1 60); do vm "grep -q 'OpenClash Start Successful' /tmp/openclash.log" 2>/dev/null && break; sleep 2; done
   local v; v=$(vm "opkg status luci-app-openclash | sed -n 's/^Version: //p'")
   if [ "$v" = 0.48.002 ] && vm "pidof clash" >/dev/null; then echo "stock $v, core up"
   else result FAIL boot "stock VM: version '$v', core $(vm 'pidof clash' || echo down)"; exit 1; fi
   vm "cat > /tmp/oc-hot.ipk" < "$PKG"
   echo "package on the VM: $(vm 'sha256sum /tmp/oc-hot.ipk')"
}

hot_install() {
   echo "== hot install over stock"
   vm "tar -xzOf /tmp/oc-hot.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh"
   local out v; step hot-install hot 600 "sh /tmp/oc-hot.sh /tmp/oc-hot.ipk"; out=$OUT
   v=$(vm "opkg status luci-app-openclash | sed -n 's/^Version: //p'")
   if grep -q 'hot install: done, every core kept its pid' <<< "$out" && [ "$v" = "$WANT_VER" ]; then
      result PASS hot-install "$(grep 'running cores after' <<< "$out"), installed $v"
   else result FAIL hot-install "installed '$v' (want $WANT_VER); $(grep 'hot install:' <<< "$out" | tail -1)"; fi
}

part_release() {
   prep
   echo "== red: release tests on stock 0.48.002"
   local out
   step stock-version-scheme-reported st-vs 300 "sh /root/rel-tests/release/version-scheme.sh"; out=$OUT
   # stock's version_compare predates the scheme (sort -V or an awk of the digits): reported, not gated
   if [ "$(count ' want ' "$out")" -ge 7 ]; then result PASS stock-version-scheme-reported "$(count ' want ' "$out") comparisons, $(count '^FAIL' "$out") FAIL on stock (not gated)"
   else result FAIL stock-version-scheme-reported "$(count ' want ' "$out") comparison lines"; fi
   # on stock the updater runs a real "opkg update" per case and retries it: minutes
   step stock-updater-source-red st-us 2400 "sh /root/rel-tests/release/updater-source.sh"; out=$OUT
   local miss=""
   for u in u01 u02 u03 u04 u05 u06 u07; do grep -q "^FAIL $u " <<< "$out" || miss="$miss $u"; done
   if [ -z "$miss" ] && grep -qE '^DONE fails=[1-9]' <<< "$out"; then
      result PASS stock-updater-source-red "$(grep '^DONE' <<< "$out"); u01-u07 (where the plugin is fetched from) all FAIL on stock"
   else result FAIL stock-updater-source-red "not red where meant to be:${miss:- DONE line missing or 0 fails}"; fi

   echo "== rollout: hot install over stock, continuity of instance 1"
   ROLLOUT_LOG=/work/rollout.log bash /src/multi-instance/host/rollout.sh "$PKG" > /work/rollout.out 2>&1; local rc=$?
   cat /work/rollout.out
   [ "$rc" = 0 ] && result PASS rollout "$(grep -c '^VERDICT PASS' /work/rollout.out) checks; $(grep -m1 '^cont:' <(sed -n '/^== end/,$p' /work/rollout.out))" \
      || result FAIL rollout "rc=$rc; $(grep '^VERDICT FAIL' /work/rollout.out | tr '\n' ';')"
   local v; v=$(vm "opkg status luci-app-openclash | sed -n 's/^Version: //p'")
   [ "$v" = "$WANT_VER" ] && result PASS installed-version "$v" || result FAIL installed-version "'$v', want $WANT_VER"

   echo "== green: release tests on the package"
   step version-scheme vs 300 "sh -c 'sh /root/rel-tests/release/version-scheme.sh; echo rc=\$?'"; out=$OUT
   if grep -q '^rc=0$' <<< "$out" && [ "$(count ' want ' "$out")" -ge 21 ] && [ "$(count '^FAIL' "$out")" = 0 ]; then
      result PASS version-scheme "$(count ' want ' "$out") comparisons, 0 FAIL"
   else result FAIL version-scheme "$(count ' want ' "$out") comparisons, $(count '^FAIL' "$out") FAIL, $(grep '^rc=' <<< "$out")"; fi
   step updater-source us 2400 "sh -c 'sh /root/rel-tests/release/updater-source.sh; echo rc=\$?'"; out=$OUT
   if grep -q '^rc=0$' <<< "$out" && grep -q '^DONE fails=0$' <<< "$out" && [ "$(count '^PASS' "$out")" -ge 14 ]; then
      result PASS updater-source "$(count '^PASS' "$out") PASS, 0 FAIL"
   else result FAIL updater-source "$(count '^PASS' "$out") PASS, $(count '^FAIL' "$out") FAIL, $(grep '^DONE' <<< "$out")"; fi

   echo "== bundled dashboards, served by the core at :9090/ui/<name>/ as LuCI opens them"
   vm "ls -d /usr/share/openclash/ui/*/; uci -q get openclash.config.default_dashboard; grep -E '^external-ui' /etc/openclash/a.yaml"
   for i in $(seq 1 30); do curl -s -m 3 -o /dev/null http://127.0.0.1:9090/ && break; sleep 2; done
   pgrep -f 'TCP-LISTEN:19090' >/dev/null || (setsid socat TCP-LISTEN:19090,fork,reuseaddr TCP:127.0.0.1:9090 < /dev/null > /dev/null 2>&1 &)
   out=$(python3 /src/vm/inside/dash_check.py http://127.0.0.1:9090 metacubexd zashboard); echo "$out"
   for d in metacubexd zashboard; do
      l=$(grep "^DASH .* $d:" <<< "$out")
      case "$l" in "DASH PASS"*) result PASS "dashboard-$d" "${l#DASH PASS }" ;; *) result FAIL "dashboard-$d" "${l:-no line}" ;; esac
   done
}

part_suite() {
   prep; hot_install
   echo "== multi-instance suite (setup.sh, run.sh)"
   local out miss=""
   step multi-instance mi 2400 "sh -c 'sh /root/mi-tests/setup.sh; sleep 60; sh /root/mi-tests/run.sh'"; out=$OUT
   for t in $(seq -w 1 17); do grep -qE "^(PASS|FAIL) t$t:" <<< "$out" || miss="$miss t$t"; done
   if grep -q '^DONE failures=0$' <<< "$out" && [ -z "$miss" ] && [ "$(count '^FAIL' "$out")" = 0 ]; then
      result PASS multi-instance "$(count '^PASS' "$out") PASS, 0 FAIL, t01-t17 all reported"
   else result FAIL multi-instance "$(count '^PASS' "$out") PASS, $(count '^FAIL' "$out") FAIL, $(grep '^DONE' <<< "$out" || echo 'no DONE')${miss:+, not reported:$miss}"; fi
}

part_catchall() {
   prep; hot_install
   echo "== run-catchall: c01, a client of instance 2 resolving on port 53, then c02-c07"
   local out out2 miss=""
   step run-catchall ca1 1200 "sh /root/mi-tests/run-catchall.sh c01_base_guard"; out=$OUT
   client-test.sh ocB 53 f1-dns 2>&1 | tail -2
   step run-catchall ca2 1800 "env CA_SETUP=0 sh /root/mi-tests/run-catchall.sh c02_down_instance c03_reload_keeps c05_self_overlap c06_v6_drift c07_apply_mid_reload"; out2=$OUT
   grep -qE '^(PASS|FAIL) c01:' <<< "$out" || miss="$miss c01"
   for c in c02 c03 c05 c06 c07; do grep -qE "^(PASS|FAIL) $c:" <<< "$out2" || miss="$miss $c"; done
   local f=$(( $(count '^FAIL' "$out") + $(count '^FAIL' "$out2") )) p=$(( $(count '^PASS' "$out") + $(count '^PASS' "$out2") ))
   if grep -q '^DONE failures=0$' <<< "$out" && grep -q '^DONE failures=0$' <<< "$out2" && [ -z "$miss" ] && [ "$f" = 0 ]; then
      result PASS run-catchall "$p PASS, 0 FAIL, c01 c02 c03 c05 c06 c07 all reported"
   else result FAIL run-catchall "$p PASS, $f FAIL${miss:+, not reported:$miss}"; fi
}

"part_$PART"
