#!/bin/bash
# suite.sh <part> <package>: one part of run.sh, in its own test container on a fresh copy of the
# stock image (TXE-12963). Prints "RESULT PASS|FAIL <name>: <detail>" per check; run.sh fails a
# check that is missing, so a part that stops early fails every check it did not reach.
#   release   release tests on stock (updater-source.sh must be red), rollout.sh (hot install
#             over stock and continuity), release tests on the package, the bundled dashboards
#   suite     hot install over stock, then multi-instance/setup.sh and run.sh
#   catchall  hot install over stock, then multi-instance/run-catchall.sh
# and of above9.sh (TXE-13739):
#   above9    instances 1, 2, 9, 10, 13, 20 and 21 together (multi-instance/run-above9.sh), a
#             client of each, instance 2 removed, a plain reinstall and a reboot
#   stock     hot install over stock, a plain reinstall, a reboot: instance 1 as it was
#   scale     instances 1 and 10..41 started at once, a reboot, some restarted and removed under
#             open connections (an 8 vCPU, 4 GiB VM)
#   reboots   REBOOTS (8) reboots with instances 1, 2 and 10, the firewall config checked each time
#   update    an in-app update with instances 2, 10, 13, 20 and 21
#   p1        the same from v0.48.002_p1 with instances 1 and 2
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
   step one-line-fields ol 120 "sh -c 'sh /root/rel-tests/release/one-line-fields.sh; echo rc=\$?'"; out=$OUT
   if grep -q '^rc=0$' <<< "$out" && [ "$(count '^PASS' "$out")" = 7 ]; then result PASS one-line-fields "7 PASS, 0 FAIL"
   else result FAIL one-line-fields "$(count '^PASS' "$out") PASS, $(count '^FAIL' "$out") FAIL"; fi
   step server-names sn 120 "sh -c 'sh /root/rel-tests/release/server-names.sh; echo rc=\$?'"; out=$OUT
   if grep -q '^rc=0$' <<< "$out" && [ "$(count '^PASS' "$out")" = 5 ]; then result PASS server-names "5 PASS, 0 FAIL"
   else result FAIL server-names "$(count '^PASS' "$out") PASS, $(count '^FAIL' "$out") FAIL"; fi
   step plain-profile pp 120 "sh -c 'sh /root/rel-tests/release/plain-profile.sh; echo rc=\$?'"; out=$OUT
   if grep -q '^rc=0$' <<< "$out" && [ "$(count '^PASS' "$out")" = 8 ]; then result PASS plain-profile "8 PASS, 0 FAIL"
   else result FAIL plain-profile "$(count '^PASS' "$out") PASS, $(count '^FAIL' "$out") FAIL"; fi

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

# --- above9.sh -----------------------------------------------------------------------------
A9="sh /root/mi-tests/run-above9.sh"
numbers() { vm "$A9 numbers"; }
# a9 <seconds> <step...>: steps of run-above9.sh, one RESULT each
a9() {
   local secs=$1 t; shift
   for t in "$@"; do
      step "$t" "$t" "$secs" "$A9 $t"
      if grep -q '^DONE failures=0$' <<< "$OUT" && grep -q '^PASS' <<< "$OUT" && ! grep -q '^FAIL' <<< "$OUT"; then result PASS "$t" "$(count '^PASS' "$OUT") PASS, 0 FAIL"
      else result FAIL "$t" "$(grep '^FAIL' <<< "$OUT" | head -2 | tr '\n' ';')"; fi
   done
}
# clients <check> <n...>: a client of each instance gets a fake-ip of that instance's own range
# on port 53 (instance 1: on its DNS port) and reaches that instance's exit (odd A, even B)
clients() {
   local check=$1 n ip r range want ns=ocB from bad="" good=""; shift
   for n in "$@"; do
      if [ "$n" = 1 ]; then ns=ocA; from=10.0.0.100; r="@10.0.0.1 -p 7874"; range=198.18.0.1/16
      else
         ns=ocB; from=10.40.0.$((100 + n)); r="@10.40.0.1"; range=$(vm "uci -q get openclash_$n.config.fakeip_range")
         ip -n ocB addr replace "$from/24" dev eth0
      fi
      want=127.0.0.2; [ $((n % 2)) = 0 ] && want=127.0.0.3
      ip=$(ip netns exec "$ns" dig -b "$from" +short +time=3 +tries=3 $r whoami.test | head -1)
      r=$(ip netns exec "$ns" curl -s -m 8 --interface "$from" --resolve "whoami.test:8099:${ip:-192.0.2.1}" "http://whoami.test:8099/i$n")
      if python3 -c 'import ipaddress,sys; sys.exit(ipaddress.ip_address(sys.argv[1]) not in ipaddress.ip_interface(sys.argv[2]).network)' "${ip:-192.0.2.1}" "$range" 2>/dev/null && grep -q "^exit=$want " <<< "$r"; then good="$good $n:$ip"
      else bad="$bad $n(dns '$ip' of $range, http '$r', want $want)"; fi
   done
   [ -z "$bad" ] && result PASS "$check" "each client by its own instance:$good" || result FAIL "$check" "$bad"
}
# cores <n...>: wait until these instances run, their last start put the rules in place, and no
# firewall reload is under way (WAN coming up after a boot starts one); prints those that do not
cores() {
   local n i f quiet=0
   for n in "$@"; do
      f=/tmp/openclash_$n.log; [ "$n" = 1 ] && f=/tmp/openclash.log
      for i in $(seq 1 90); do vm "awk '/OpenClash Start Running/ { ok = 0 } /OpenClash Start Successful/ { ok = 1 } END { exit !ok }' $f" 2>/dev/null && continue 2; sleep 2; done
      echo -n " $n"
   done
   for i in $(seq 1 90); do
      if vm "ps w | grep -q '[o]penclash.* reload'" 2>/dev/null; then quiet=0; else quiet=$((quiet + 1)); fi
      [ "$quiet" -ge 10 ] && return 0
      sleep 1
   done
   echo -n " (a firewall reload does not end)"
}
# same <check> <numbers before> <detail> <n...>: these instances run, and no number changed
same() {
   local check=$1 before=$2 what=$3 down now; shift 3
   down=$(cores "$@"); now=$(numbers)
   [ -z "$down" ] && [ -n "$before" ] && [ "$now" = "$before" ] && result PASS "$check" "$what: instances $* run, every number as before" \
      || result FAIL "$check" "$what: not up:${down:- none}; $(diff <(echo "$before") <(echo "$now") | head -4 | tr '\n' ' ')"
}
# the package's own scripts keep or restore the settings and start every instance again: instance 1 during
# the install, the others one after another after it, so their old cores run on for a while (TXE-13744)
plain_install() { # <check> <n...>
   local check=$1 before pids p i; shift; before=$(numbers); pids=$(vm "$A9 pids")
   step "$check" plain 900 "opkg install --force-reinstall /tmp/oc-hot.ipk; echo opkg=\$?"
   grep -qx opkg=0 <<< "$OUT" || { result FAIL "$check" "opkg failed"; return; }
   for p in $pids; do
      for i in $(seq 1 90); do vm "kill -0 $p" 2>/dev/null || continue 2; sleep 2; done
      result FAIL "$check" "core $p was not replaced within 180 s"; return
   done
   same "$check" "$before" "plain reinstall (backup and restore)" "$@"
}
reboot_vm() { # <check> <n...>
   local check=$1 before i boot; shift; before=$(numbers)
   boot=$(vm "cat /proc/sys/kernel/random/boot_id")
   vm "sync; reboot" >/dev/null 2>&1
   for i in $(seq 1 90); do sleep 2; [ "$(vm 'cat /proc/sys/kernel/random/boot_id' 2>/dev/null || echo "$boot")" != "$boot" ] && { boot=""; break; }; done
   [ -z "$boot" ] || { result FAIL "$check" "the VM did not reboot"; return; }
   same "$check" "$before" "reboot" "$@"
}

part_above9() {
   prep; hot_install
   a9 900 a01_default_limit a02_mixed a03_numbers a04_luci
   clients clients-of-seven 1 2 9 10 13 20 21
   a9 1200 a05_refusals a06_settings a07_never_catch_all a10_fw4_reload a11_excl_race a12_stop_mid_reload a13_services a14_dnsmasq a16_rules_lock a17_dnsmasq_of_2 a18_no_rewrite a19_external_firewall
   clients clients-after-refusals 1 2 9 10 13 20 21
   a9 600 a08_remove_two
   clients clients-without-2 1 9 10 13 20 21
   plain_install reinstall 1 9 10 13 20 21
   a9 120 a09_firewall
   clients clients-after-reinstall 1 9 10 13 20 21
   reboot_vm reboot 1 9 10 13 20 21
   a9 300 a13_services
   a9 120 a09_firewall
   clients clients-after-reboot 1 9 10 13 20 21
}

part_stock() {
   prep
   local before; before=$(vm "uci show openclash | grep -E '_port=|fakeip_range|config_path|enable='; ip rule show | grep fwmark")
   hot_install
   [ -n "$before" ] && [ "$(vm "uci show openclash | grep -E '_port=|fakeip_range|config_path|enable='; ip rule show | grep fwmark")" = "$before" ] && result PASS stock-unchanged "ports, range, config and mark of instance 1 as on stock" || result FAIL stock-unchanged "instance 1 changed"
   OUT=$(vm "[ ! -e /etc/config/openclash_instances ] && sh /usr/share/openclash/openclash_instance.sh settings 2>&1; echo rc=\$?")
   grep -qx limit=9 <<< "$OUT" && [ "$(wc -l <<< "$OUT")" = 7 ] && grep -qx rc=0 <<< "$OUT" && result PASS default-limit "limit 9, no settings file" || result FAIL default-limit "not 9: $OUT"
   plain_install reinstall 1
   reboot_vm reboot 1
   clients clients 1
   vm "cat > /tmp/b.yaml" < "$VMI/b.yaml" # gone with the reboot
   a9 900 a15_parallel_start
}

many_clients() { # many_clients <check> <mode args...>: scale-clients.py with its last line as result
   local check=$1 rc; shift
   OUT=$(python3 /src/vm/inside/scale-clients.py "$@"); rc=$?
   [ "$rc" = 0 ] && result PASS "$check" "$OUT" || result FAIL "$check" "$OUT"
}
part_scale() {
   local all n t0 stop=/work/stream.stop i boot before
   prep; hot_install
   all=$(seq -s, 10 41); for n in $(seq 10 41); do ip -n ocB addr replace "10.40.0.$((100 + n))/24" dev eth0; done
   all=1,$all
   a9 900 s01_add_many s02_start_all
   many_clients clients-of-33 stable 5 60 "$all"
   before=$(numbers)
   boot=$(vm "cat /proc/sys/kernel/random/boot_id")
   t0=$(date +%s)
   vm "sync; reboot" >/dev/null 2>&1
   many_clients ready-after-reboot stable 45 420 "$all"
   echo "seconds from the reboot command; the VM's uptime now: $(vm 'cut -d. -f1 /proc/uptime') s, $(( $(date +%s) - t0 )) s since the command"
   [ -n "$boot" ] && [ "$(vm "cat /proc/sys/kernel/random/boot_id")" != "$boot" ] && [ "$(numbers)" = "$before" ] && result PASS rebooted "a new boot, every number as before" || result FAIL rebooted "same boot or changed numbers"
   cores 1 $(seq 10 41) > /work/notup; [ -s /work/notup ] && echo "not up:$(cat /work/notup)"
   a9 300 s03_after_boot
   # streams of everyone while 15, 27, 33 restart and 20, 36 go
   rm -f "$stop"
   python3 /src/vm/inside/scale-clients.py stream "$stop" "$all" > /work/streams & local sp=$!
   sleep 5
   a9 400 s04_middle
   touch "$stop"; wait "$sp"
   cat /work/streams
   OUT=$(awk '$1 !~ /^(15|20|27|33|36)$/ { n++; split($2, a, "="); split($3, g, "="); if ($4 != "end=open" || a[2] < 20 || g[2] > 3) bad = bad " " $0 ";"; if (g[2] > m) m = g[2] } END { print n " streams, longest gap " m " s;" bad; exit !(n == 28 && bad == "") }' /work/streams) \
      && result PASS open-connections "$OUT" || result FAIL open-connections "$OUT"
   many_clients clients-after-middle stable 5 60 "1,$(seq -s, 10 19),$(seq -s, 21 35),$(seq -s, 37 41)"
   a9 400 s05_fw4_reload
}

# REBOOTS reboots, each followed by a check of the whole firewall config
part_reboots() {
   prep; hot_install
   a9 400 r01_setup
   local k i boot ok=0 n=${REBOOTS:-8}
   for k in $(seq 1 "$n"); do
      boot=$(vm "cat /proc/sys/kernel/random/boot_id")
      vm "sync; reboot" >/dev/null 2>&1
      for i in $(seq 1 90); do sleep 2; [ "$(vm 'cat /proc/sys/kernel/random/boot_id' 2>/dev/null || echo "$boot")" != "$boot" ] && { boot=""; break; }; done
      [ -z "$boot" ] || { echo "REBOOT $k: FAIL the VM did not reboot"; break; }
      OUT=$(vm "$A9 r02_boot" 2>&1); echo "REBOOT $k: $(grep -E '^(PASS|FAIL)' <<< "$OUT" | head -1)"
      grep -q '^PASS r02' <<< "$OUT" && ok=$((ok + 1))
      # the next one starts from a whole config
      grep -q '^PASS r02' <<< "$OUT" || vm "uci show firewall | grep openclash; uci set firewall.openclash=include; uci set firewall.openclash.type=script; uci set firewall.openclash.path=/var/etc/openclash.include; uci commit firewall"
   done
   [ "$ok" = "$n" ] && result PASS reboots "$ok of $n reboots with the whole firewall config" || result FAIL reboots "$ok of $n reboots with the whole firewall config"
}

part_update() {
   prep; hot_install
   # the same package with a later version: what the next release is to the updater
   local d=/work/newpkg; rm -rf "$d"; mkdir -p "$d/c"
   tar -xzf "$PKG" -C "$d"; tar -xzf "$d/control.tar.gz" -C "$d/c"
   sed -i 's/^Version: .*/Version: 0.48.002_p99/' "$d/c/control"
   tar --owner=0 --group=0 -czf "$d/control.tar.gz" -C "$d/c" .
   tar -czf "$d/new.ipk" -C "$d" ./debian-binary ./data.tar.gz ./control.tar.gz
   vm "cat > /tmp/oc-new.ipk" < "$d/new.ipk"
   for n in 110 120 121; do ip -n ocB addr replace "10.40.0.$n/24" dev eth0; done
   a9 300 u01_setup
   many_clients clients-before stable 3 60 1,10,20,21
   a9 900 u02_update
   many_clients clients-after-update stable 5 90 1,10,20,21
   reboot_vm reboot 1 2 10 20
   a9 60 u03_boot
   many_clients clients-after-reboot stable 5 90 1,10,20
}

part_p1() {
   prep
   local new=$PKG want=$WANT_VER
   PKG=/state/dl/luci-app-openclash_0.48.002_p1_all.ipk
   vm "cat > /tmp/oc-hot.ipk" < "$PKG"
   WANT_VER=$(tar -xzOf "$PKG" ./control.tar.gz | tar -xzO ./control | sed -n 's/^Version: //p')
   hot_install
   PKG=$new WANT_VER=$want
   step two-instances two 600 "sh /root/mi-tests/rollout-b.sh"
   vm "uci set openclash_2.config.enable_redirect_dns=2; uci -q delete openclash_2.config.instance_src_cidr; uci add_list openclash_2.config.instance_src_cidr=10.40.0.102/32; uci commit openclash_2"
   step two-instances two2 300 "/etc/init.d/openclash_2 restart"
   OUT=$(cores 2); [ -z "$OUT" ] || echo "not up:$OUT"
   clients p1-clients 1 2
   local uci1 uci2 rules
   uci1=$(vm "md5sum /etc/config/openclash /etc/config/openclash_2"); rules=$(vm "ip rule show | grep fwmark | sort")
   vm "cat > /tmp/oc-hot.ipk" < "$PKG"
   # the helper checks that both cores keep their pids
   hot_install
   uci2=$(vm "md5sum /etc/config/openclash /etc/config/openclash_2")
   [ "$uci1" = "$uci2" ] && [ "$(vm "ip rule show | grep fwmark | sort")" = "$rules" ] && result PASS p1-unchanged "both UCI files and marks as before the hot install" || result FAIL p1-unchanged "$uci1 -> $uci2"
   clients clients-after-hot 1 2
   plain_install reinstall 1 2
   [ "$(vm "md5sum /etc/config/openclash_2")" = "$(tail -1 <<< "$uci1")" ] && result PASS p1-restored "UCI file of instance 2 restored byte for byte" || result FAIL p1-restored "openclash_2 changed"
   clients clients-after-reinstall 1 2
   reboot_vm reboot 1 2
   a9 300 a13_services
   [ "$(vm "ip rule show | grep fwmark | sed 's/^[0-9]*://' | sort")" = "$(sed 's/^[0-9]*://' <<< "$rules" | sort)" ] && result PASS p1-marks "marks and tables as on p1 after the reboot" || result FAIL p1-marks "$(vm 'ip rule show | grep fwmark')"
   clients clients-after-reboot 1 2
}

"part_$PART"
