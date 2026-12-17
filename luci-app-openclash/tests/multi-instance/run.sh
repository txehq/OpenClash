#!/bin/sh
# Multi-instance regression checks (TXE-12019, docs/multi-instance.md), one per review finding
# of PR #1. Run on an OpenWrt 24.10 test router with this package and two instances set up by
# setup.sh; never on a production router. A firewall reload drops ssh sessions, so start it
# detached and read the output file afterwards:
#   setsid sh /root/mi-tests/run.sh [test...] > /tmp/mi-tests.out 2>&1 &
# Each test prints one PASS or FAIL line with the reason.

D=$(dirname "$0")
. "$D/lib.sh"

t01_kill_scope() {
   # stopping instance 2 from LuCI must leave instance 1's core alone
   T=t01; luci_login
   wait_core 2 up 60
   local p1 p1b
   p1=$(core_pid 1)
   luci 2 "action?action=stop" >/dev/null
   wait_core 2 down 30
   sleep 3
   p1b=$(core_pid 1)
   if [ -n "$p1" ] && [ "$p1" = "$p1b" ]; then pass "instance 1 core pid $p1 -> $p1b (unchanged)"
   else fail "instance 1 core pid $p1 -> ${p1b:-none} after stopping instance 2"; fi
   luci 2 "action?action=start" >/dev/null
   wait_core 2 up 90
}

t02_group_fragments() {
   # the groups fragment written for instance 2 must be the one its merge reads
   T=t02
   local gf cfg
   gf=$(OC_INSTANCE=2 sh -c '. /usr/share/openclash/instance.sh; echo "/tmp/yaml${OC_SFX}_groups.yaml"')
   cfg=/tmp/mi-t02.yaml
   printf 'proxies:\n- {name: n1, type: socks5, server: 127.0.0.1, port: 1}\nproxy-groups:\n- {name: OLD, type: select, proxies: [n1]}\n' > "$cfg"
   printf 'proxy-groups:\n- {name: NEW, type: select, proxies: [DIRECT]}\n' > "$gf"
   OC_INSTANCE=2 sh -c '. /usr/share/openclash/instance.sh; ruby -ryaml -rYAML -I /usr/share/openclash -E UTF-8 -e "require %q(uci); UCI.send(:merge_fragments, ARGV[0])" '"$cfg"
   if grep -q 'name: NEW' "$cfg"; then pass "proxy-groups of $gf merged into the config"
   else fail "proxy-groups after merge: $(grep -c 'proxy-groups' "$cfg") (NEW group from $gf missing)"; fi
   rm -f "$cfg" "$gf"
}

t03_tmp_names() {
   # instance 1's cleanup glob must not reach the temp files of instance 2
   T=t03
   local f bad=""
   for f in groups servers provider; do
      name=$(OC_INSTANCE=2 sh -c '. /usr/share/openclash/instance.sh; ruby -I /usr/share/openclash -e "require %q(uci); puts UCI::'"$(echo $f | tr a-z A-Z | sed 's/PROVIDER/PROVIDERS/')"'_FILE"')
      case "$name" in /tmp/yaml_[!0-9]*) bad="$bad $name" ;; esac
   done
   [ -z "$bad" ] && pass "instance 2 fragment files are outside /tmp/yaml_[!0-9]*" || fail "instance 2 fragment files matched by instance 1's rm glob:$bad"
}

t04_overwrite_modules() {
   # an enabled overwrite module of instance 2 must be processed at its start
   T=t04
   echo '# t04 test module, does nothing' > /etc/openclash_2/overwrite/t04mod
   uci -q delete openclash_2.t04mod
   uci set openclash_2.t04mod=config_overwrite
   uci set openclash_2.t04mod.name=t04mod
   uci set openclash_2.t04mod.enable=1
   uci set openclash_2.t04mod.order=9
   uci add_list openclash_2.t04mod.config=all
   uci commit openclash_2
   : > /tmp/openclash_2.log
   /etc/init.d/openclash_2 restart >/dev/null 2>&1
   wait_core 2 up 90
   if grep -q 'Processing Overwrite Module【t04mod】' /tmp/openclash_2.log; then pass "module t04mod processed by instance 2"
   else fail "no 'Processing Overwrite Module【t04mod】' in /tmp/openclash_2.log"; fi
   uci delete openclash_2.t04mod; uci commit openclash_2
   rm -f /etc/openclash_2/overwrite/t04mod
}

t05_quick_start_file() {
   # instance 2's quick-start record must watch its own UCI file
   T=t05
   local first i=0
   # the start rewrites the file: wait for it after the restart of the test before
   while [ "$i" -lt 60 ]; do
      [ -s /tmp/openclash_2.change ] && [ -n "$(ubus call service list '{"name":"openclash_2"}' | grep '"running": true')" ] && break
      sleep 1; i=$((i + 1))
   done
   first=$(head -1 /tmp/openclash_2.change 2>/dev/null | sed 's/ #edited time#.*//')
   [ "$first" = "/etc/config/openclash_2" ] && pass "/tmp/openclash_2.change watches $first" || fail "/tmp/openclash_2.change watches '$first'"
}

t06_watchdog_sets() {
   # instance 2's watchdog puts the servers of its proxies into oc2_localnetwork, the set
   # its rules read, not into instance 1's localnetwork
   T=t06
   local cfg=/etc/openclash_2/config/b.yaml ip=203.0.113.7 i=0
   uci set openclash_2.config.skip_proxy_address=1; uci commit openclash_2
   grep -q "$ip" "$cfg" || sed -i "s/^proxies:$/proxies:\n  - {name: t06-dummy, type: socks5, server: $ip, port: 1080}/" "$cfg"
   nft delete element inet fw4 localnetwork "{ $ip }" 2>/dev/null
   restart_wait 2
   while [ "$i" -lt 90 ]; do
      nft list set inet fw4 oc2_localnetwork 2>/dev/null | grep -q "$ip" && break
      sleep 1; i=$((i + 1))
   done
   local in2 in1
   in2=$(nft list set inet fw4 oc2_localnetwork 2>/dev/null | grep -c "$ip")
   in1=$(nft list set inet fw4 localnetwork 2>/dev/null | grep -c "$ip")
   if [ "$in2" = 1 ] && [ "$in1" = 0 ]; then pass "proxy server $ip in oc2_localnetwork after ${i}s, not in localnetwork"
   else fail "proxy server $ip: in oc2_localnetwork=$in2, in instance 1's localnetwork=$in1 (after ${i}s)"; fi
   sed -i "/t06-dummy/d" "$cfg"
   uci set openclash_2.config.skip_proxy_address=0; uci commit openclash_2
   nft delete element inet fw4 localnetwork "{ $ip }" 2>/dev/null
}

t07_custom_firewall() {
   # rules of instance 2's custom firewall script are tagged, guarded and not duplicated
   T=t07
   local s=/etc/openclash_2/custom/openclash_custom_firewall_rules.sh n tagged
   cp -f "$s" /tmp/mi-t07.bak
   cat > "$s" <<'EOS'
#!/bin/sh
. /usr/share/openclash/log.sh
LOG_TIP "Start Add Custom Firewall Rules..."
nft add rule inet fw4 dstnat ip protocol tcp tcp dport 65000 counter comment '"t07 custom"'
exit 0
EOS
   restart_wait 2; restart_wait 2
   n=$(nft list chain inet fw4 dstnat | grep -c 't07 custom')
   tagged=$(nft list chain inet fw4 dstnat | grep 't07 custom' | grep -c 'saddr @oc2_openclash_src.*\[oc2\] t07 custom')
   if [ "$n" = 1 ] && [ "$tagged" = 1 ]; then pass "one guarded [oc2] rule after two restarts"
   else fail "$n 't07 custom' rules after two restarts, $tagged guarded and tagged [oc2]"; fi
   cp -f /tmp/mi-t07.bak "$s"
   /etc/init.d/openclash_2 restart >/dev/null 2>&1; wait_core 2 up 90
   nft -a list chain inet fw4 dstnat | grep 't07 custom' | sed 's/.*# handle //' | while read -r h; do nft delete rule inet fw4 dstnat handle "$h"; done
}

t08_running_state() {
   # with instance 2 stopped and instance 1 running, instance 2 reports not running
   T=t08; luci_login
   /etc/init.d/openclash_2 stop >/dev/null 2>&1; wait_core 2 down 30
   local out
   out=$(luci 2 runtime_stats)
   case "$out" in
      # as upstream: false, or the key left out when procd no longer knows the service
      *'"service_running": true'*|*'"online": true'*) fail "runtime_stats of stopped instance 2: $out" ;;
      *'"online": false'*) pass "runtime_stats of stopped instance 2: $out" ;;
      *) fail "runtime_stats of stopped instance 2: $out" ;;
   esac
   /etc/init.d/openclash_2 start >/dev/null 2>&1; wait_core 2 up 90
}

t09_shared_core() {
   # "remove all cores" on instance 2 must not empty the shared core directory
   T=t09; luci_login
   cp -a /etc/openclash/core /tmp/mi-t09-core
   touch /etc/openclash/core/t09_marker
   luci 2 remove_all_core >/dev/null
   if [ -f /etc/openclash/core/t09_marker ] && [ -f /etc/openclash/core/clash_meta ]; then pass "shared /etc/openclash/core kept"
   else fail "shared /etc/openclash/core emptied by instance 2: $(ls /etc/openclash/core | tr '\n' ' ')"; fi
   rm -rf /etc/openclash/core; mv /tmp/mi-t09-core /etc/openclash/core
   rm -f /etc/openclash/core/t09_marker
   local sz
   sz=$(luci 2 backup_only_core | wc -c)
   [ "$sz" -gt 100000 ] && pass "core backup from instance 2 holds the core ($sz bytes)" || fail "core backup from instance 2 is $sz bytes"
}

t10_fakeip_defaults() {
   # every instance number gets a fake-ip range that overlaps no other default
   T=t10
   local out
   out=$(lua -e '
      package.path = "/usr/lib/lua/?.lua;" .. package.path
      local OCI = require "luci.openclash_instance"
      local r = { [1] = "198.18.0.1/16" }
      for n = 2, OCI.MAX do r[n] = OCI.defaults(n).fakeip_range or "198.18.0.1/16" end
      for a = 1, OCI.MAX do for b = a + 1, OCI.MAX do
         if OCI.cidr_overlap(r[a], r[b]) then print(a .. ":" .. r[a] .. " overlaps " .. b .. ":" .. r[b]) end
      end end')
   [ -z "$out" ] && pass "fake-ip defaults 1..9 distinct" || fail "$(echo "$out" | head -3 | tr '\n' ';')"
}

alive() { kill -0 "$1" 2>/dev/null && echo alive || echo dead; }

t11_kill_strays() {
   # a LuCI stop kills what upstream's kill_process killed (every process whose ps line has
   # openclash, clash or mihomo), but only the ones of the selected instance: the init's
   # ruby helpers (-I "/usr/share/openclash", no trailing slash) and downloads into /tmp
   T=t11; luci_login
   wait_core 1 up 60; wait_core 2 up 60
   local r1 r2 d1 d2 c1 got want
   env -u OC_INSTANCE ruby -I "/usr/share/openclash" -e 'sleep 300' >/dev/null 2>&1 & r1=$!
   OC_INSTANCE=2 ruby -I "/usr/share/openclash" -e 'sleep 300' >/dev/null 2>&1 & r2=$!
   env -u OC_INSTANCE sh -c 'sleep 300; true' dl /tmp/openclash_t11.download >/dev/null 2>&1 & d1=$!
   env -u OC_INSTANCE sh -c 'sleep 300; true' dl /tmp/openclash_2_t11.download >/dev/null 2>&1 & d2=$!
   sleep 1; c1=$(core_pid 1)
   luci 2 "action?action=stop" >/dev/null; wait_core 2 down 30; sleep 2
   got="ruby1=$(alive $r1) dl1=$(alive $d1) core1=$([ "$(core_pid 1)" = "$c1" ] && echo kept || echo changed) ruby2=$(alive $r2) dl2=$(alive $d2)"
   want="ruby1=alive dl1=alive core1=kept ruby2=dead dl2=dead"
   [ "$got" = "$want" ] && pass "stop of instance 2: $got" || fail "stop of instance 2: $got (want $want)"
   luci 1 "action?action=stop" >/dev/null; wait_core 1 down 30; sleep 2
   got="ruby1=$(alive $r1) dl1=$(alive $d1)"
   [ "$got" = "ruby1=dead dl1=dead" ] && pass "stop of instance 1: $got" || fail "stop of instance 1: $got (want ruby1=dead dl1=dead)"
   { kill $r1 $r2 $d1 $d2; wait; } 2>/dev/null
   luci 1 "action?action=start" >/dev/null; luci 2 "action?action=start" >/dev/null
   wait_core 1 up 90; wait_core 2 up 90
}

t12_nft_file_forms() {
   # the nft wrapper of the custom firewall script reads -f -, /dev/stdin, --file X,
   # --file=X and -I dir -f X, and fails loudly on a file it cannot read
   T=t12
   local w=/usr/share/openclash/nft-bin/nft f=/tmp/mi-t12.nft k rc n bad=""
   rule() { echo "add rule inet fw4 dstnat tcp dport 6510$1 counter comment \"t12 $1\""; }
   # the guard set comes with the firewall rules, after the core of the last start
   k=0; while [ "$k" -lt 90 ] && ! nft list set inet fw4 oc2_openclash_src >/dev/null 2>&1; do sleep 1; k=$((k + 1)); done
   rule 1 | OC_INSTANCE=2 OC_SRC_GUARD=1 $w -f - ; rc=$?
   rule 2 | OC_INSTANCE=2 OC_SRC_GUARD=1 $w -f /dev/stdin
   rule 3 > $f; OC_INSTANCE=2 OC_SRC_GUARD=1 $w --file $f
   rule 4 > $f; OC_INSTANCE=2 OC_SRC_GUARD=1 $w --file=$f
   rule 5 > $f; OC_INSTANCE=2 OC_SRC_GUARD=1 $w -I /tmp -f $f
   for k in 1 2 3 4 5; do
      n=$(nft list chain inet fw4 dstnat | grep 'saddr @oc2_openclash_src' | grep -c "\[oc2\] t12 $k\"")
      [ "$n" = 1 ] || bad="$bad form$k=$n"
   done
   OC_INSTANCE=2 OC_SRC_GUARD=1 $w -f /tmp/mi-t12.missing 2>/dev/null; rc=$?
   grep -q 'nft: cannot read /tmp/mi-t12.missing' /tmp/openclash_2.log || bad="$bad missing-file-not-logged"
   [ "$rc" != 0 ] || bad="$bad missing-file-rc=0"
   nft -a list chain inet fw4 dstnat | grep 't12 ' | sed 's/.*# handle //' | while read -r k; do nft delete rule inet fw4 dstnat handle "$k"; done
   rm -f $f
   [ -z "$bad" ] && pass "-f -, /dev/stdin, --file, --file=, -I dir -f: one guarded [oc2] rule each; missing file rc=$rc and logged" || fail "wrong:$bad"
}

t13_service_running_upstream() {
   # instance 1 stopped: runtime_stats as upstream 0.48.002, service_running left out
   # (procd answers {}); config_upload.js acts on service_running === false
   T=t13; luci_login
   /etc/init.d/openclash stop >/dev/null 2>&1; wait_core 1 down 30; sleep 2
   local out
   out=$(luci 1 runtime_stats)
   case "$out" in
      *service_running*) fail "runtime_stats of stopped instance 1: $out (upstream leaves service_running out)" ;;
      *'"online": false'*) pass "runtime_stats of stopped instance 1: $out" ;;
      *) fail "runtime_stats of stopped instance 1: $out" ;;
   esac
   /etc/init.d/openclash start >/dev/null 2>&1; wait_core 1 up 90
}

t14_restore_sync() {
   # "Restore defaults" of instance 2 answers after the reset (stopped, defaults), and
   # answers an error when the reset fails
   T=t14; luci_login
   wait_core 2 up 60
   local code p cp en
   code=$(luci 2 restore -o /dev/null -w '%{http_code}')
   p=$(core_pid 2); cp=$(uci -q get openclash_2.config.config_path); en=$(uci -q get openclash_2.config.enable)
   if [ "$code" = 200 ] && [ -z "$p" ] && [ -z "$cp" ] && [ "$en" = 0 ]; then pass "reply $code after the reset: core none, config_path none, enable 0"
   else fail "reply $code while core=${p:-none} config_path=${cp:-none} enable=$en"; fi
   mv /usr/share/openclash/res/default.uci /tmp/mi-t14.default.uci
   code=$(luci 2 restore -o /dev/null -w '%{http_code}')
   mv /tmp/mi-t14.default.uci /usr/share/openclash/res/default.uci
   [ "$code" = 500 ] && pass "failed reset answers $code" || fail "failed reset answers $code"
   uci set openclash_2.config.config_path=/etc/openclash_2/config/b.yaml
   uci set openclash_2.config.enable=1; uci commit openclash_2
   restart_wait 2
}

t15_catch_all_check() {
   # instance 1 may serve every source next to instances with lists; no other instance may,
   # and lists still may not overlap (TXE-12019 rollout)
   T=t15
   local L=/usr/share/openclash/openclash_instance.lua out1 out3 outo saved
   saved=$(uci -q get openclash.config.instance_src_cidr)
   uci -q delete openclash.config.instance_src_cidr; uci commit openclash
   out1=$(lua "$L" check 1 2>&1); r1=$?
   /usr/share/openclash/openclash_instance.sh add 3 >/dev/null 2>&1
   uci set openclash_3.config.enable=1; uci commit openclash_3
   out3=$(lua "$L" check 3 2>&1); r3=$?
   uci add_list openclash_3.config.instance_src_cidr=10.40.0.128/25; uci commit openclash_3
   outo=$(lua "$L" check 3 2>&1); ro=$?
   /usr/share/openclash/openclash_instance.sh remove 3 >/dev/null 2>&1
   for c in $saved; do uci add_list openclash.config.instance_src_cidr="$c"; done; uci commit openclash
   if [ "$r1" = 0 ]; then pass "empty instance 1 next to instance 2 accepted"
   else fail "empty instance 1 refused: $out1"; fi
   if [ "$r3" != 0 ] && echo "$out3" | grep -q "only instance 1 may serve every source"; then pass "empty instance 3 refused"
   else fail "empty instance 3: rc=$r3 $out3"; fi
   if [ "$ro" != 0 ] && echo "$outo" | grep -q "overlaps"; then pass "overlapping list of instance 3 refused"
   else fail "overlapping instance 3: rc=$ro $outo"; fi
}

# signature of the rules instance 1 owns, without counters (state.sh)
own_sig() { sh "$D/state.sh" | sed -n 's/.*sig1=\([^ ]*\).*/\1/p'; }

t16_ranges_drift() {
   # check-ranges finds a live set that differs from UCI, apply-ranges repairs it in place:
   # no core restarts, instance 1's own rules keep their handles
   T=t16
   local p1 p2 s1 out rc
   wait_core 2 up 60
   p1=$(core_pid 1); p2=$(core_pid 2); s1=$(own_sig)
   nft delete element inet fw4 oc2_openclash_src '{ 10.40.0.0/16 }'
   out=$(sh /usr/share/openclash/openclash_instance.sh check-ranges 2>&1); rc=$?
   if [ "$rc" != 0 ] && echo "$out" | grep -q "DRIFT: oc2_openclash_src"; then pass "drift found: $(echo "$out" | head -1)"
   else fail "check-ranges rc=$rc after deleting an element: $out"; fi
   sh /usr/share/openclash/openclash_instance.sh apply-ranges >/dev/null 2>&1
   out=$(sh /usr/share/openclash/openclash_instance.sh check-ranges 2>&1); rc=$?
   if [ "$rc" = 0 ] && [ "$(core_pid 1)" = "$p1" ] && [ "$(core_pid 2)" = "$p2" ] && [ "$(own_sig)" = "$s1" ]; then
      pass "apply-ranges repaired it; cores $p1 $p2 and instance 1 rules ($s1) unchanged"
   else fail "after apply-ranges rc=$rc cores $p1->$(core_pid 1) $p2->$(core_pid 2) sig $s1->$(own_sig): $out"; fi
}

t17_commit_trigger() {
   # a commit through rpcd (LuCI's Save & Apply) puts a new list into the running instances
   T=t17
   local p1 p2 got=
   wait_core 2 up 60
   # two commits 2 s apart, as two quick Save & Apply
   ubus call uci set '{"config":"openclash_2","section":"config","values":{"instance_src_cidr":["10.40.0.0/16","10.42.0.0/24"]}}'
   ubus call uci commit '{"config":"openclash_2"}'
   sleep 2
   p1=$(core_pid 1); p2=$(core_pid 2)
   ubus call uci set '{"config":"openclash_2","section":"config","values":{"instance_src_cidr":["10.40.0.0/16","10.41.0.0/24"]}}'
   ubus call uci commit '{"config":"openclash_2"}'
   local i=0
   while [ "$i" -lt 30 ]; do
      sleep 1; i=$((i + 1))
      # membership, not text: auto-merge lists 10.40.0.0/16 and 10.41.0.0/24 as one range
      nft get element inet fw4 oc2_openclash_src '{ 10.41.0.1 }' >/dev/null 2>&1 && got=10.41.0.0/24 && break
   done
   if [ -n "$got" ] && sh /usr/share/openclash/openclash_instance.sh check-ranges >/dev/null 2>&1 && [ "$(core_pid 1)" = "$p1" ] && [ "$(core_pid 2)" = "$p2" ]; then
      pass "10.41.0.0/24 live ${i} s after the commit, cores $p1 $p2 unchanged"
   else fail "after the commit: element=${got:-missing} cores $p1->$(core_pid 1) $p2->$(core_pid 2)"; fi
   ubus call uci set '{"config":"openclash_2","section":"config","values":{"instance_src_cidr":["10.40.0.0/16"]}}'
   ubus call uci commit '{"config":"openclash_2"}'
   i=0
   while [ "$i" -lt 30 ] && nft get element inet fw4 oc2_openclash_src '{ 10.41.0.1 }' >/dev/null 2>&1; do sleep 1; i=$((i + 1)); done
}

# t01, t09 and t11 last: on a broken build they stop every core or empty the shared core
TESTS="${*:-t02_group_fragments t03_tmp_names t04_overwrite_modules t05_quick_start_file t06_watchdog_sets t07_custom_firewall t08_running_state t10_fakeip_defaults t12_nft_file_forms t13_service_running_upstream t14_restore_sync t15_catch_all_check t16_ranges_drift t17_commit_trigger t11_kill_strays t09_shared_core t01_kill_scope}"
for t in $TESTS; do "$t"; done
echo "DONE failures=$FAILS"
