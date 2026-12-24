#!/bin/bash
# Rollout continuity test on the test host (TXE-12019): the OpenWrt test VM ("vmssh") with
# client netns ocA (10.0.0.0/24, instance 1) and ocB (10.40.0.0/24), and the test exits
# (exits.py). Never against a production router. It runs in the test container of
# tests/vm (TXE-12963), which holds vmssh, client-test.sh and the VM's LuCI on 127.0.0.1:8081;
# OC_VM_BIN names another directory with vmssh and client-test.sh.
#   rollout.sh <ipk> [plain]   plain: step a is a plain "opkg install --force-reinstall"
#                              (the only way before the hot install helper)
# Runs cont.py from ocA through instance 1 across the steps
#   a) hot install over the running build, b) instance 2 with 10.40.0.0/24 started,
#   c) 10.50.0.0/24 added to instance 2 live, d) instance 2 stopped and removed
# and prints, per step, instance 1's core pid and rule signature (state.sh), the drift check
# and the continuity counters, then one VERDICT line per check and "ROLLOUT PASS" or
# "ROLLOUT FAIL" (exit 1).
set -u
D=$(cd "$(dirname "$0")" && pwd)
B=${OC_VM_BIN:-$D/../../vm/inside}
IPK=$1
MODE=${2:-hot}
T=/tmp/oc-cont-A.json
LOG=${ROLLOUT_LOG:-/tmp/oc-rollout.log}
{
vm() { "$B/vmssh" "$@"; }
# a VM command that may reload the firewall: run detached, wait for its output file
vmrun() { vm "sh /root/mi-tests/detached.sh /tmp/rollout-step.out $1"; for i in $(seq 1 ${2:-120}); do vm "[ -f /tmp/rollout-step.out.done ]" && break; sleep 1; done; vm "cat /tmp/rollout-step.out"; }
cont() { python3 -c "import json;d=json.load(open('$T'));print('cont: seconds=%(seconds)s tcp_resets=%(tcp_resets)s ticks=%(ticks)s tcp_max_gap=%(tcp_max_gap)ss udp_sent=%(udp_sent)s udp_lost=%(udp_lost)s udp_max_gap=%(udp_max_gap)ss exits=%(exits)s'%d, 'first_errors=%s' % d['tcp_errors'][:3])"; }
state() { sleep ${PAUSE:-20}; echo "== $1"; vm "sh /root/mi-tests/state.sh; sh /usr/share/openclash/openclash_instance.sh check-ranges 2>&1 || echo check-ranges-rc=\$?"; cont; }

sudo rm -f $T $T.stop
sudo ip netns exec ocA python3 "$D/cont.py" 10.0.0.1 7874 $T > /tmp/oc-cont-A.log 2>&1 &
sleep 8
state "before: stock running"

cat "$IPK" | vm "cat > /tmp/oc-hot.ipk"
if [ "$MODE" = plain ]; then
   echo "-- a) plain opkg install --force-reinstall"
   vmrun "opkg install --force-reinstall /tmp/oc-hot.ipk" 300 | grep -E 'Installing|Configuring|rror'
else
   vm "tar -xzOf /tmp/oc-hot.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh"
   echo "-- a) hot install"
   vmrun "sh /tmp/oc-hot.sh /tmp/oc-hot.ipk" 300 | grep 'hot install'
fi
sleep 5
state "a) after hot install"

echo "-- b) instance 2 with 10.40.0.0/24, started"
vmrun "sh /root/mi-tests/rollout-b.sh" 180
sleep 5
state "b) instance 2 running"
"$B/client-test.sh" ocB 7974 b-instance2 2>&1 | tail -2

echo "-- c) 10.50.0.0/24 added to instance 2 live"
vmrun "sh /root/mi-tests/rollout-c.sh" 60
sleep 3
state "c) 10.50.0.0/24 live"
"$B/client-test.sh" ocB 7974 c-instance2 2>&1 | tail -2

echo "-- c2) LuCI Save & Apply: 10.60.0.0/24 added to instance 2 (rpcd commit, procd config.change trigger)"
python3 "$D/luci_apply.py" http://127.0.0.1:8081 "$B/vmssh" openclash_2 10.40.0.0/24 10.50.0.0/24 10.60.0.0/24
sleep 6
vm "echo oc2_openclash_src: \$(nft list set inet fw4 oc2_openclash_src | grep elements); echo openclash_excl: \$(nft list set inet fw4 openclash_excl | grep elements)"
# membership, not the listing (nft wraps a long set over lines): instance 2 serves 10.60.0.0/24, instance 1 excludes it
vm "for s in oc2_openclash_src openclash_excl; do nft get element inet fw4 \$s '{ 10.60.0.1 }' >/dev/null 2>&1 && echo c2-member: 10.60.0.1 in \$s || echo c2-member: 10.60.0.1 missing from \$s; done"
state "c2) 10.60.0.0/24 through LuCI"

echo "-- d) instance 2 stopped and removed"
vmrun "sh /root/mi-tests/rollout-d.sh" 120
sleep 5
state "d) instance 2 removed"
"$B/client-test.sh" ocB 7874 d-instance1 2>&1 | tail -2

sudo touch $T.stop; sleep 2
echo "== end"; cont

echo "-- e) instance 2 back, then a full fw4 reload (the firewall includes regenerate every instance)"
vmrun "sh /root/mi-tests/rollout-b.sh" 180 | tail -2
vmrun "sh /root/mi-tests/rollout-c.sh" 60 | head -1
sleep 5
vm "nft -s list table inet fw4" > /tmp/oc-fw4-before.txt
vm "sh /usr/share/openclash/openclash_instance.sh check-ranges"
vmrun "fw4 reload" 60 >/dev/null
for i in $(seq 1 60); do
   vm "grep -c 'Reload OpenClash Firewall Rules' /tmp/openclash_2.log" 2>/dev/null | grep -q '[1-9]' && break; sleep 1
done
sleep 25
vm "nft -s list table inet fw4" > /tmp/oc-fw4-after.txt
vm "sh /usr/share/openclash/openclash_instance.sh check-ranges; echo check-ranges-rc=\$?"
# canonical form: nft lists sets and chains in creation order, a reload creates them anew
python3 "$D/fw4norm.py" /tmp/oc-fw4-before.txt > /tmp/oc-fw4-before.norm
python3 "$D/fw4norm.py" /tmp/oc-fw4-after.txt > /tmp/oc-fw4-after.norm
echo "fw4 table before reload: $(wc -l < /tmp/oc-fw4-before.norm) lines md5 $(md5sum < /tmp/oc-fw4-before.norm | cut -c1-12)"
echo "fw4 table after reload:  $(wc -l < /tmp/oc-fw4-after.norm) lines md5 $(md5sum < /tmp/oc-fw4-after.norm | cut -c1-12)"
diff /tmp/oc-fw4-before.norm /tmp/oc-fw4-after.norm && echo "fw4 table identical after the reload (canonical form, no counters)"
} 2>&1 | tee "$LOG"
python3 "$D/rollout_verdict.py" "$LOG" "$MODE"
