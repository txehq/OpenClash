#!/bin/sh
# Checks of instance numbers above 9 (TXE-13739), on the test VM only, next to run.sh. Instances
# 1, 2, 9, 10, 13, 20 and 21 run together: 1 serves every source, each other one a single client
# address, 10.40.0.(100+N). tests/vm/inside/suite.sh runs the steps in order, with the clients and
# the reboot between them:
#   run-above9.sh <step...>   numbers and pids are helpers, the others print PASS/FAIL lines
D=$(dirname "$0")
. "$D/lib.sh"
RS=/usr/share/openclash/openclash_instance.sh
ALL="1 2 9 10 13 20 21"
KEYS="http_port socks_port proxy_port mixed_port dns_port tproxy_port cn_port"

sfx() { [ "$1" = 1 ] || echo "_$1"; }
opt() { uci -q get "openclash$(sfx "$1").config.$2"; }
ids() { OC_INSTANCE="$1" sh -c '. /usr/share/openclash/instance.sh; echo "$OC_FWMARK $OC_ROUTE_TABLE"'; }
existing() { echo 1; ls /etc/config | sed -n 's/^openclash_\([1-9][0-9]*\)$/\1/p' | sort -n; }
settings() { # settings <option> <value>
   touch /etc/config/openclash_instances
   uci set openclash_instances.settings=instances
   uci -q delete "openclash_instances.settings.$1"
   [ -z "$2" ] || uci set "openclash_instances.settings.$1=$2"
   uci commit openclash_instances
}
wait_started() { # wait_started <n> [seconds]: its last start put the firewall rules in place
   local i=0
   while [ "$i" -lt "${2:-120}" ]; do
      tail -n 3 "/tmp/openclash$(sfx "$1").log" 2>/dev/null | grep -q 'Start Successful' && [ -n "$(core_pid "$1")" ] && return 0
      sleep 1; i=$((i + 1))
   done
   return 1
}

# every number of every instance, one line each: no upgrade, reinstall or reboot changes it
numbers() {
   local n k
   for n in $(existing); do
      printf '%s:' "$n"
      for k in $KEYS; do printf ' %s=%s' "$k" "$(opt "$n" "$k")"; done
      printf ' fakeip=%s mark,table=%s src=%s\n' "$(opt "$n" fakeip_range)" "$(ids "$n" | tr ' ' ',')" "$(opt "$n" instance_src_cidr)"
   done
}

pids() { local n; for n in $(existing); do core_pid "$n"; done; }

# the lines only one of two files has (the VM has no diff)
changed() { { grep -vxFf "$2" "$1" | sed 's/^/- /'; grep -vxFf "$1" "$2" | sed 's/^/+ /'; } | head -6 | tr '\n' ' '; }

# what removing another instance must not change of instance n: process, files, rules, route
fingerprint() {
   local n="$1" m t
   set -- $(ids "$n"); m=$1; t=$2
   echo "pid $(core_pid "$n")"
   find "/etc/openclash_$n" "/etc/config/openclash_$n" "/etc/init.d/openclash_$n" "/lib/upgrade/keep.d/luci-app-openclash_$n" \
      "/usr/share/ucitrack/luci-app-openclash_$n.json" -type f ! -name cache.db -exec md5sum {} + | sort -k2
   ls "/etc/rc.d/S99openclash_$n" "/var/etc/openclash_$n.include"
   # the log and the other temp files still exist (their content moves on)
   ls -i "/tmp/openclash_$n.log"
   grep -c "#openclash_$n-" /etc/crontabs/root
   nft -a list table inet fw4 | awk -v p="oc${n}_" -v q="[oc$n]" '
      /^\t(chain|set) / { on = (index($2, p) == 1) } on || index($0, q) || index($0, p)
      # what follows the last chain is the table's, not the instance's
      /^\t}/ { on = 0 }' | \
      sed 's/counter packets [0-9]* bytes [0-9]*/counter/' | md5sum
   ip rule show | grep "fwmark $m " | sed 's/^[0-9]*://'
   ip route show table "$t"
}

# ---------------------------------------------------------------------------------------
a01_default_limit() {
   # without the settings file the limit is 9
   T=a01
   local out
   out=$(sh "$RS" add 10 2>&1); rc=$?
   if [ "$rc" != 0 ] && echo "$out" | grep -q 'above the instance limit 9' && [ "$(echo "$out" | wc -l)" = 1 ] && [ ! -f /etc/config/openclash_10 ]; then pass "add 10 refused by default: $out"
   else fail "add 10 without settings: rc=$rc $out"; fi
}

a02_mixed() {
   T=a02
   local n out addr x ok
   settings limit 21
   uci -q delete openclash.config.instance_src_cidr; uci commit openclash
   for n in 2 9 10 13 20 21; do
      out=$(sh "$RS" add "$n" 2>&1) || { fail "add $n: $out"; continue; }
      x=b.yaml; [ $((n % 2)) = 1 ] && x=a.yaml
      [ "$x" = b.yaml ] && cp /tmp/b.yaml "/etc/openclash_$n/config/$x" || cp /etc/openclash/config/a.yaml "/etc/openclash_$n/config/$x"
      uci set "openclash_$n.config.config_path=/etc/openclash_$n/config/$x"
      uci add_list "openclash_$n.config.instance_src_cidr=10.40.0.$((100 + n))/32"
      uci set "openclash_$n.config.enable_redirect_dns=2"
      uci set "openclash_$n.config.enable=1"
      uci commit "openclash_$n"
      "/etc/init.d/openclash_$n" start >/dev/null 2>&1
      wait_started "$n" || fail "instance $n did not start: $(grep 'Not Started\|Error' "/tmp/openclash_$n.log" | tail -1)"
   done
   restart_wait 1; sleep 3
   ok=""
   for n in $ALL; do [ -n "$(core_pid "$n")" ] && ok="$ok $n:$(core_pid "$n")"; done
   [ "$(echo $ok | wc -w)" = 7 ] && pass "7 cores together (instance:pid):$ok" || fail "cores up:$ok"
   numbers
}

a03_numbers() {
   # no number is shared, each is live, and 1, 2 and 9 have what they always had
   T=a03
   local n p dup out="" m t
   dup=$(for n in $ALL; do for k in $KEYS; do opt "$n" "$k"; done; done | sort | uniq -d | tr '\n' ' ')
   [ "$(for n in $ALL; do opt "$n" dns_port; done | wc -l)" = 7 ] && [ -z "$dup" ] && pass "49 ports, none shared" || fail "shared ports: $dup"
   dup=$(for n in $ALL; do ids "$n"; done | sort | uniq -d)
   [ -z "$dup" ] && pass "7 marks and route tables, none shared" || fail "shared marks: $dup"
   for n in $ALL; do
      set -- $(ids "$n"); m=$1; t=$2
      ip rule show | grep -q "fwmark $m lookup $t" && ip route show table "$t" | grep -q '^local default dev lo' || out="$out $n(mark $m table $t)"
      p=$(opt "$n" dns_port)
      netstat -lnup 2>/dev/null | grep ":$p " | grep -q " $(core_pid "$n")/" || out="$out $n(dns $p not its core's)"
   done
   [ -z "$out" ] && pass "every mark routes to its own table, every DNS port is its own core's" || fail "not live:$out"
   cat > /tmp/a03.want <<-EOW
	1: http_port=7890 socks_port=7891 proxy_port=7892 mixed_port=7893 dns_port=7874 tproxy_port=7895 cn_port=9090 mark,table=0x162,354
	2: http_port=7990 socks_port=7991 proxy_port=7992 mixed_port=7993 dns_port=7974 tproxy_port=7995 cn_port=9190 mark,table=0x163,355
	9: http_port=8690 socks_port=8691 proxy_port=8692 mixed_port=8693 dns_port=8674 tproxy_port=8695 cn_port=9890 mark,table=0x16a,362
	EOW
   numbers | grep -E '^[129]:' | sed 's/ fakeip=[^ ]*//; s/ src=.*//' > /tmp/a03.have
   if cmp -s /tmp/a03.want /tmp/a03.have && [ "$(opt 2 fakeip_range) $(opt 9 fakeip_range)" = "198.19.0.1/19 198.19.224.1/19" ]; then pass "instances 1, 2 and 9 keep their ports, marks, tables and ranges"
   else fail "numbers of 1, 2, 9 changed: $(changed /tmp/a03.want /tmp/a03.have)"; fi
   out=$(lua -e '
      package.path = "/usr/lib/lua/?.lua;" .. package.path
      local I, u = require "luci.openclash_instance", require("uci").cursor()
      local l = I.list()
      for a = 1, #l do for b = a + 1, #l do
         local x = u:get(I.pkg(l[a]), "config", "fakeip_range") or "198.18.0.1/16"
         local y = u:get(I.pkg(l[b]), "config", "fakeip_range") or "198.18.0.1/16"
         if I.cidr_overlap(x, y) then print(l[a] .. ":" .. x .. " " .. l[b] .. ":" .. y) end
      end end')
   [ -z "$out" ] && pass "7 fake-ip ranges, none overlaps" || fail "fake-ip overlap: $out"
   out=$(sh "$RS" check-ranges 2>&1) && pass "$out" || fail "check-ranges: $(echo "$out" | head -3)"
}

a04_luci() {
   # LuCI selects a two-digit instance and tells its processes from those of 1 and 2
   T=a04
   local out n
   luci_login
   out=$(luci 13 instances | jsonfilter -e '@.current' -e '@.instances[*].id' | tr '\n' ' ')
   [ "$out" = "13 1 2 9 10 13 20 21 " ] && pass "LuCI lists and selects instance 13" || fail "LuCI instances: $out"
   # its add button: only 2..9, also when those are all taken and the limit leaves 11 free
   [ "$(luci 1 instances | jsonfilter -e '@.next_free')" = 3 ] || fail "LuCI offers $(luci 1 instances | jsonfilter -e '@.next_free'), not 3"
   for n in 3 4 5 6 7 8; do touch "/etc/config/openclash_$n"; done
   local token; token=$(luci 1 settings | grep -oE '"token": *"[0-9a-f]+"|name="token" value="[0-9a-f]+"' | head -1 | grep -oE '[0-9a-f]{16,}')
   out=$(luci 1 instance_add -d "token=$token")
   [ -z "$(luci 1 instances | jsonfilter -e '@.next_free')" ] && echo "$out" | grep -q 'Instances 2 to 9 all exist' && [ ! -f /etc/config/openclash_11 ] && pass "LuCI's add button never takes a number from 10 up: $out" || fail "LuCI add with 2..9 taken: $out"
   for n in 3 4 5 6 7 8; do [ -s "/etc/config/openclash_$n" ] || rm -f "/etc/config/openclash_$n"; done
   out=$(lua -e '
      package.path = "/usr/lib/lua/?.lua;" .. package.path
      local I = require "luci.openclash_instance"
      for _, n in ipairs(I.list()) do for _, p in ipairs(I.core_pids(n)) do
         if I.pid_instance(p) ~= n then print(n .. " seen as " .. tostring(I.pid_instance(p))) end
      end end')
   [ -z "$out" ] && pass "every core belongs to its own instance" || fail "$out"
}

refused() { # refused <what> <text>: start 11 is refused with <text> in its log
   local l
   : > /tmp/openclash_11.log
   /etc/init.d/openclash_11 start >/dev/null 2>&1
   sleep 1
   l=$(grep 'Not Started' /tmp/openclash_11.log | grep -F "$2" | head -1)
   if [ -n "$l" ] && [ -z "$(core_pid 11)" ]; then pass "$1: $(echo "$l" | sed 's/.*【//; s/】.*//')"
   else fail "$1: core '$(core_pid 11)', log: $(tail -2 /tmp/openclash_11.log | tr '\n' ' ')"; fi
}
with() { # with <option> <value> <what> <text>: refused with that option, then put back
   local old; old=$(opt 11 "$1")
   uci set "openclash_11.config.$1=$2"; uci commit openclash_11
   refused "$3" "$4"
   uci set "openclash_11.config.$1=$old"; uci commit openclash_11
}

a05_refusals() {
   T=a05
   local out rc p m t f
   out=$(sh "$RS" add 22 2>&1); rc=$?
   [ "$rc" != 0 ] && echo "$out" | grep -q 'above the instance limit 21' && pass "add past the limit: $out" || fail "add 22 rc=$rc: $out"
   sh "$RS" add 11 >/dev/null 2>&1 || fail "add 11"
   cp /tmp/b.yaml /etc/openclash_11/config/b.yaml
   uci set openclash_11.config.config_path=/etc/openclash_11/config/b.yaml
   uci set openclash_11.config.enable=1; uci commit openclash_11
   refused "no source CIDRs" "has no source CIDRs"
   uci add_list openclash_11.config.instance_src_cidr=0.0.0.0/0; uci commit openclash_11
   refused "every source" "wider than a /8"
   uci -q delete openclash_11.config.instance_src_cidr
   uci add_list openclash_11.config.instance_src_cidr=10.40.0.120/30; uci commit openclash_11
   refused "CIDR" "overlaps 10.40.0.120/32 of instance 20"
   uci -q delete openclash_11.config.instance_src_cidr
   uci add_list openclash_11.config.instance_src_cidr=10.40.0.111/32; uci commit openclash_11
   set -- $(ids 20)
   with dns_port "$(opt 20 dns_port)" "port" "is also used by instance 20 (dns_port)"
   with instance_fwmark "$1" "mark" "is also used by instance 20"
   with instance_fwmark 0x163 "mark of a fixed instance" "is also used by instance 2"
   with instance_route_table "$2" "route table" "is also used by instance 20"
   with fakeip_range "$(opt 13 fakeip_range)" "fake-ip range" "of instance 13"
   with fakeip_range 198.19.8.1/21 "fake-ip range of a fixed instance" "overlaps 198.19.0.1/19 of instance 2"
   # the same against what the router itself uses
   set -- $(ids 11); m=$1; t=$2; p=$(opt 11 cn_port); f=$(opt 11 fakeip_range)
   with cn_port 80 "port in use" "port 80 (cn_port) of instance 11 is already in use"
   ip rule add fwmark "$m" lookup 77; refused "live mark" "is already used by the routing rule"; ip rule del fwmark "$m" lookup 77
   ip route add 192.0.2.0/24 dev lo table "$t"; refused "live route table" "already holds the route"; ip route del 192.0.2.0/24 dev lo table "$t"
   ip route add "${f%.1/*}.64/28" dev lo; refused "live route" "overlaps the route"; ip route del "${f%.1/*}.64/28" dev lo
   settings limit 10
   refused "start past the limit" "instance 11 is above the instance limit 10"
   settings limit 21
   /etc/init.d/openclash_11 start >/dev/null 2>&1
   wait_started 11 && pass "and starts when nothing clashes" || fail "instance 11 with its own numbers: $(grep 'Not Started' /tmp/openclash_11.log | tail -1)"
   sh "$RS" remove 11 >/dev/null 2>&1 && [ -z "$(core_pid 11)" ] && [ ! -e /etc/openclash_11 ] || fail "remove 11"
   sh "$RS" plan 11 >/dev/null && pass "a removed instance leaves nothing that clashes" || fail "plan 11: $(sh "$RS" plan 11)"
   # a new instance has no leftovers: the same rule and route from elsewhere are a clash
   ip rule add fwmark "$m" lookup "$t"
   out=$(sh "$RS" add 11 2>&1) && fail "add 11 over a foreign rule" || pass "add, foreign rule: $(echo "$out" | head -1)"
   ip rule del fwmark "$m" lookup "$t"
   ip rule add fwmark 0x4001/0xff00 lookup 77
   out=$(sh "$RS" plan 11 2>&1) && fail "masked rule missed" || pass "add, masked rule: $(echo "$out" | head -1)"
   ip rule del fwmark 0x4001/0xff00 lookup 77
   # 13 disabled but still running counts
   uci set openclash_13.config.enable=0; uci commit openclash_13
   out=$(uci set openclash_20.config.dns_port="$(opt 13 dns_port)"; uci commit openclash_20; sh "$RS" check 20)
   echo "$out" | grep -q 'of instance 20 is also used by instance 13' && pass "a disabled instance that runs: $(echo "$out" | head -1)" || fail "disabled but running 13 missed: $out"
   uci set openclash_20.config.dns_port=20104; uci commit openclash_20
   uci set openclash_13.config.enable=1; uci commit openclash_13
}

a06_settings() {
   T=a06
   local out rc before
   before=$(numbers)
   t() { # t <option> <value> <text>
      settings "$1" "$2"
      out=$(sh "$RS" settings 2>&1 >/dev/null); rc=$?
      [ "$rc" = 1 ] && echo "$out" | grep -qF "$3" && pass "$1=$2: $(echo "$out" | grep -F "$3" | head -1)" || fail "$1=$2: rc=$rc $out"
      settings "$1" ""
      [ "$1" = limit ] && settings limit 21
   }
   t limit 300 "must be a number from 9 to 264"
   t port_base 8600 "the http_port of instance 9"
   t mark_base 0x160 "the mark of instance 3"
   t table_base 250 "the system's route table 253"
   t fakeip_pool 198.19.0.0/24 "is not an IPv4 range that holds a /21"
   # control and 31 engineers need all of 198.19.0.0/16, of which 2 and 9 have a /19 each
   t limit 41 "has room for 24 of the 32 instances 10..41 (instance 2 has 198.19.0.1/19, instance 9 has 198.19.224.1/19)"
   settings limit 41
   uci add_list openclash_instances.settings.fakeip_pool=198.19.0.0/16
   uci add_list openclash_instances.settings.fakeip_pool=100.64.0.0/16; uci commit openclash_instances
   sh "$RS" settings >/dev/null 2>&1 && pass "limit 41 with a second pool" || fail "second pool: $(sh "$RS" settings 2>&1 >/dev/null)"
   settings fakeip_pool ""; settings limit 21
   # an instance 2..9 added later is checked against those from 10 up
   out=$(sh "$RS" add 3 2>&1); rc=$?
   [ "$rc" != 0 ] && echo "$out" | grep -q 'fake-ip range 198.19.32.1/19 of instance 3 overlaps' && [ ! -f /etc/config/openclash_3 ] && pass "add 3: $(echo "$out" | head -1)" || fail "add 3: rc=$rc $out"
   [ "$(numbers)" = "$before" ] && pass "no setting renumbered an instance" || fail "numbers changed"
}

a07_never_catch_all() {
   # a firewall reload with an empty list in UCI: instance 20 serves nobody, not everybody
   T=a07
   local out
   uci -q delete openclash_20.config.instance_src_cidr; uci commit openclash_20
   : > /tmp/openclash_20.log
   /etc/init.d/openclash_20 reload manual >/dev/null 2>&1
   local i=0; while [ "$i" -lt 60 ] && ! grep -q 'Firewall Reload Successful' /tmp/openclash_20.log; do sleep 1; i=$((i + 1)); done
   out=$(for c in dstnat mangle_prerouting; do nft list chain inet fw4 "$c"; done | grep 'oc20' | grep -v 'saddr @oc20_openclash_src')
   if nft list chain inet fw4 dstnat | grep -q oc20_ && [ -z "$out" ] && ! nft list set inet fw4 oc20_openclash_src | grep -q elements; then pass "every rule of instance 20 is guarded by its empty source set"
   else fail "instance 20 without a list: ${out:-$(nft list set inet fw4 oc20_openclash_src 2>&1 | tr -d '\n\t')}"; fi
   uci add_list openclash_20.config.instance_src_cidr=10.40.0.120/32; uci commit openclash_20
   sh "$RS" apply-ranges >/dev/null 2>&1
   out=$(sh "$RS" check-ranges 2>&1) && pass "list back: $out" || fail "check-ranges: $out"
}

a08_remove_two() {
   T=a08
   local n
   sleep 5
   for n in 9 10 13 20 21; do fingerprint "$n" > "/tmp/a08.$n.before" 2>&1; done
   [ "$(grep -c . /tmp/a08.20.before)" -ge 20 ] || fail "fingerprint of 20 is short: $(head -5 /tmp/a08.20.before)"
   echo pid1 "$(core_pid 1)" > /tmp/a08.1
   sh "$RS" remove 2 > /tmp/a08.out 2>&1; rc=$?
   sleep 3
   [ "$rc" = 0 ] && [ -z "$(core_pid 2)" ] && [ -z "$(ls -d /etc/openclash_2 /etc/config/openclash_2 /etc/init.d/openclash_2 /tmp/openclash_2.log 2>/dev/null)" ] && pass "instance 2 removed" || fail "remove 2: rc=$rc $(cat /tmp/a08.out)"
   for n in 9 10 13 20 21; do
      fingerprint "$n" > "/tmp/a08.$n.after" 2>&1
      if cmp -s "/tmp/a08.$n.before" "/tmp/a08.$n.after"; then pass "instance $n untouched: $(head -1 "/tmp/a08.$n.after"), files, rules and routes"
      else fail "instance $n changed: $(changed "/tmp/a08.$n.before" "/tmp/a08.$n.after")"; fi
   done
   [ "pid1 $(core_pid 1)" = "$(cat /tmp/a08.1)" ] && pass "instance 1 kept $(cat /tmp/a08.1)" || fail "instance 1 core changed"
   sh "$RS" check-ranges >/dev/null 2>&1 && pass "check-ranges matches" || fail "check-ranges: $(sh "$RS" check-ranges 2>&1 | head -2)"
}

a10_fw4_reload() {
   # a full fw4 reload wipes the rules of every instance; those of 2..9 reload one after
   # another, those from 10 up after them, all at once
   T=a10
   local n p r s t0 last=0 slow="" times="" done=""
   t0=$(date +%s)
   fw4 -q reload >/dev/null 2>&1 &
   while [ $(($(date +%s) - t0)) -lt 10 ] && nft list chain inet fw4 dstnat 2>/dev/null | grep -q openclash; do :; done
   while s=$(($(date +%s) - t0)); [ "$s" -lt 90 ] && [ "$(echo $done | wc -w)" -lt 7 ]; do
      r=$(nft list chain inet fw4 dstnat 2>/dev/null)
      for n in $ALL; do
         case " $done " in *" $n "*) continue ;; esac
         p="oc${n}_openclash"; [ "$n" = 1 ] && p="jump openclash"
         echo "$r" | grep -q "$p" || continue
         done="$done $n"; times="$times $n:${s}s"
         [ "$n" = 2 ] || [ "$n" = 9 ] && last=$s
         [ "$n" -ge 10 ] && [ $((s - last)) -gt 15 ] && slow="$slow $n"
      done
      sleep 1
   done
   wait
   [ "$(echo $done | wc -w)" = 7 ] && [ -z "$slow" ] && pass "rules back after a fw4 reload:$times" || fail "rules back after a fw4 reload:$times; over 15 s after 2 and 9:$slow"
   sleep 5
   # two reloads at once leave each rule once
   fw4 -q reload >/dev/null 2>&1 & fw4 -q reload >/dev/null 2>&1 & wait
   s=0; while [ "$s" -lt 60 ] && ps w | grep -q '[o]penclash.* reload'; do sleep 1; s=$((s + 1)); done; sleep 2
   r=$(nft list table inet fw4 | grep -o 'jump oc[0-9]*_openclash.*\|jump openclash.*' | sort)
   # each chain is jumped to from one place per hook; the same jump twice in one chain is a double
   p=$(for n in dstnat mangle_prerouting; do nft list chain inet fw4 "$n" | sed 's/packets [0-9]* bytes [0-9]*//' | grep 'jump o' | sort | uniq -d; done)
   [ "$(echo "$r" | wc -l)" -ge 7 ] && [ -z "$p" ] && sh "$RS" check-ranges >/dev/null 2>&1 && pass "two reloads at once: $(echo "$r" | wc -l) jumps, none twice, check-ranges matches" || fail "two reloads at once: $(echo "$p" | head -2) $(sh "$RS" check-ranges 2>&1 | head -2)"
}

a11_excl_race() {
   # instance 1 sets up its rules: its exclusion sets are there, its chains not yet. Another
   # instance's apply-ranges right then must leave the sets
   T=a11
   /etc/init.d/openclash reload revert >/dev/null 2>&1
   OC_RANGES_INST1_START=1 sh "$RS" apply-ranges >/dev/null 2>&1
   nft list set inet fw4 openclash_excl >/dev/null 2>&1 || fail "no exclusion set to test with"
   sh "$RS" apply-ranges >/dev/null 2>&1
   nft list set inet fw4 openclash_excl >/dev/null 2>&1 && pass "instance 1 keeps its exclusion sets while it sets up its rules" || fail "another instance's apply-ranges deleted the exclusion sets instance 1 is about to use"
   : > /tmp/openclash.log
   /etc/init.d/openclash reload manual >/dev/null 2>&1
   local i=0; while [ "$i" -lt 60 ] && ! grep -q 'Firewall Reload Successful' /tmp/openclash.log; do sleep 1; i=$((i + 1)); done
   sleep 1
   nft list chain inet fw4 dstnat | grep -q 'jump openclash$' && sh "$RS" check-ranges >/dev/null 2>&1 && pass "instance 1 has its rules back" || fail "instance 1 after the reload: $(sh "$RS" check-ranges 2>&1 | head -2)"
}

a12_stop_mid_reload() {
   # a stop while the background reload of instance 20 sets its rules: nothing of it stays
   T=a12
   local d i left bad=""
   for d in 5 6 7; do
      sh /var/etc/openclash_20.include
      sleep "$d"
      /etc/init.d/openclash_20 stop >/dev/null 2>&1
      i=0; while [ "$i" -lt 60 ] && ps w | grep -q '[o]penclash_20 reload'; do sleep 1; i=$((i + 1)); done
      sleep 3
      left=$(nft list table inet fw4 | grep -c 'oc20')$(ip rule show | grep -c "fwmark $(ids 20 | cut -d' ' -f1) ")
      [ "$left" = 00 ] && [ "$(opt 20 enable)" = 1 ] && [ -z "$(core_pid 20)" ] || bad="$bad ${d}s:(rules,marks $left enable $(opt 20 enable))"
      : > /tmp/openclash_20.log
      uci set openclash_20.config.enable=1; uci commit openclash_20
      /etc/init.d/openclash_20 start >/dev/null 2>&1
      wait_started 20 || bad="$bad no-start"
   done
   # a start that waits for the lock while a stop holds it adds nothing afterwards
   /etc/init.d/openclash_20 stop >/dev/null 2>&1
   (flock -x 9; sleep 12) 9>/tmp/lock/openclash_20.rules &
   : > /tmp/openclash_20.log
   /etc/init.d/openclash_20 start >/dev/null 2>&1 9>&-
   sleep 6
   : > /tmp/lock/openclash_20.stopped
   wait; sleep 5
   if [ "$(nft list table inet fw4 | grep -c oc20)" = 0 ] && ! grep -q 'Start Successful' /tmp/openclash_20.log; then pass "a start overtaken by a stop adds no rules"
   else fail "a start overtaken by a stop added rules"; fi
   /etc/init.d/openclash_20 stop >/dev/null 2>&1
   : > /tmp/openclash_20.log
   /etc/init.d/openclash_20 start >/dev/null 2>&1
   wait_started 20 || bad="$bad no-start-after-wait"
   [ -z "$bad" ] && pass "stops 5, 6 and 7 s into a reload leave no rule and no mark, and it stays enabled" || fail "stop during a reload:$bad"
   sh "$RS" check-ranges >/dev/null 2>&1 && pass "check-ranges matches" || fail "check-ranges: $(sh "$RS" check-ranges 2>&1 | head -2)"
}

services() { # every enabled instance runs exactly once, as its own procd service; prints what is wrong
   local n s p total=0
   for n in $(existing); do
      [ "$(opt "$n" enable)" = 1 ] || continue
      s="openclash$(sfx "$n")"
      p=$(ubus call service list "{\"name\":\"$s\"}" | jsonfilter -e "@['$s'].instances['openclash'].pid")
      [ -n "$p" ] && [ "$(core_pid "$n" | wc -w)" = 1 ] && [ "$p" = "$(core_pid "$n")" ] || echo "$n(service $s: '$p', cores of its home: '$(core_pid "$n")')"
      total=$((total + 1))
   done
   s=$(pidof clash | wc -w)
   [ "$s" = "$total" ] || echo "$s cores for $total enabled instances"
}
others() { local n; for n in $(existing); do [ "$n" = "$1" ] || echo "$n:$(core_pid "$n")"; done; }

a13_services() {
   T=a13
   local n bad before
   bad=$(services)
   [ -z "$bad" ] && pass "each enabled instance runs once, under its own service: $(existing | tr '\n' ' ')" || fail "$(echo $bad)"
   for n in $(existing); do
      case "$n" in 1|2|9|20) ;; *) continue ;; esac
      before=$(others "$n"); p=$(core_pid "$n")
      restart_wait "$n"; wait_started "$n"
      bad=$(services)
      [ "$(others "$n")" = "$before" ] && [ -z "$bad" ] && [ "$(core_pid "$n")" != "$p" ] && pass "restart of $n leaves the others running" || fail "restart of $n: $(echo $bad) others before: $(echo $before) after: $(echo $(others "$n"))"
   done
}

masq() { echo "$(pgrep dnsmasq | sort | tr '\n' ' ')$(uci show dhcp | md5sum | cut -c1-8) $(ls /tmp/dnsmasq*.d 2>/dev/null | grep -v '^/tmp' | sort | tr '\n' ' ')"; }
a14_dnsmasq() {
   # dnsmasq keeps its process and config through the whole life of an instance above 9, also
   # with a China bypass list; instance 2 restarts it only when it changes it
   T=a14
   local m bad=""
   m=$(masq); [ -n "$(pgrep dnsmasq)" ] || fail "no dnsmasq to test with"
   same() { [ "$(masq)" = "$m" ] || bad="$bad $1:$(masq)"; }
   sh "$RS" add 11 >/dev/null 2>&1; same create
   cp /tmp/b.yaml /etc/openclash_11/config/b.yaml
   echo bypass.test >> /etc/openclash_11/custom/openclash_custom_chnroute_pass.list
   uci set openclash_11.config.config_path=/etc/openclash_11/config/b.yaml
   uci add_list openclash_11.config.instance_src_cidr=10.40.0.111/32
   uci set openclash_11.config.china_ip_route=1
   uci set openclash_11.config.enable=1; uci set openclash_11.config.enable_redirect_dns=1; uci commit openclash_11
   refused "dnsmasq redirect" "never changes dnsmasq"; same refused
   uci set openclash_11.config.enable_redirect_dns=0; uci set openclash_11.config.enable=1; uci commit openclash_11
   /etc/init.d/openclash_11 start >/dev/null 2>&1; wait_started 11 || bad="$bad no-start"; same start
   : > /tmp/openclash_11.log
   /etc/init.d/openclash_11 restart >/dev/null 2>&1; wait_started 11 || bad="$bad no-restart"; same restart
   /etc/init.d/openclash_11 stop >/dev/null 2>&1; sleep 2; same stop
   sh "$RS" remove 11 >/dev/null 2>&1; sleep 2; same remove
   [ -z "$bad" ] && pass "dnsmasq as before through create, start, restart, stop and remove of 11: $m" || fail "dnsmasq before: $m; changed at$bad"
   [ -f /etc/config/openclash_2 ] || return
   m=$(masq); : > /tmp/openclash_2.log
   restart_wait 2; wait_started 2; sleep 2
   [ "$(masq)" = "$m" ] && pass "a restart of 2 without a dnsmasq change leaves it running" || fail "restart of 2: dnsmasq $m -> $(masq)"
   m=$(pgrep dnsmasq | sort | tr '\n' ' '); : > /tmp/openclash_2.log
   uci set openclash_2.config.enable_redirect_dns=1; uci commit openclash_2
   restart_wait 2; wait_started 2; sleep 2
   uci -q get dhcp.@dnsmasq[0].server | grep -q "127.0.0.1#7974" && [ "$(pgrep dnsmasq | sort | tr '\n' ' ')" != "$m" ] && pass "2 with a dnsmasq redirect still restarts it" || fail "2 with enable_redirect_dns=1: server '$(uci -q get dhcp.@dnsmasq[0].server)'"
   m=$(pgrep dnsmasq | sort | tr '\n' ' '); : > /tmp/openclash_2.log
   uci set openclash_2.config.enable_redirect_dns=2; uci commit openclash_2
   restart_wait 2; wait_started 2; sleep 2
   ! uci -q get dhcp.@dnsmasq[0].server | grep -q "127.0.0.1#7974" && [ "$(pgrep dnsmasq | sort | tr '\n' ' ')" != "$m" ] && pass "and again when it takes the redirect back" || fail "redirect of 2 not taken back: '$(uci -q get dhcp.@dnsmasq[0].server)'"
}

a09_firewall() { a09_firewall_of a09; }
a09_firewall_of() {
   # fw4 fails as a whole, and the router has no firewall, when one include lost its path
   T=$1
   local n bad="" out
   for n in $(existing); do [ "$(opt "$n" enable)" = 0 ] || [ "$(uci -q get "firewall.openclash$(sfx "$n").path")" = "/var/etc/openclash$(sfx "$n").include" ] || bad="$bad $n"; done
   [ -z "$bad" ] && pass "every enabled instance has its firewall include" || fail "firewall include without a path: instance$bad"
   out=$(fw4 print 2>&1 >/dev/null) && nft list chain inet fw4 input >/dev/null 2>&1 && pass "fw4 renders and is loaded" || fail "fw4: $(echo "$out" | head -1)"
   out=$(sh "$RS" check-ranges 2>&1) && pass "$out" || fail "check-ranges: $(echo "$out" | head -2 | tr '\n' ' ')"
}

# ---------------------------------------------------------------------------------------
# a16: the rules lock of 10 is held for a whole background reload, and not by what the custom
# firewall script leaves running
a16_rules_lock() {
   T=a16
   local h=/etc/openclash_10/custom/openclash_custom_firewall_rules.sh l=/tmp/lock/openclash_10.rules i=0
   cp "$h" /tmp/a16.hook; rm -f /tmp/a16.in
   printf '#!/bin/sh\ntouch /tmp/a16.in\nsleep 4\nsleep 120 &\n' > "$h"
   sh /var/etc/openclash_10.include
   while [ ! -e /tmp/a16.in ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done
   [ -e /tmp/a16.in ] || fail "the reload did not run the custom script"
   flock -n "$l" true && fail "a stop or remove can run in the middle of a background reload" || pass "the lock is held while a background reload runs"
   flock -w 40 "$l" true 2>/dev/null || sleep 15
   flock -n "$l" true && pass "free after the reload" || fail "held after the reload"
   : > /tmp/openclash_10.log; /etc/init.d/openclash_10 restart >/dev/null 2>&1; started 10 || fail "start of 10"
   sleep 3
   flock -n "$l" true && pass "free after a start whose custom script left a process running" || fail "a process of the custom script holds the lock after a start: stop and remove wait for it"
   cp /tmp/a16.hook "$h"; for i in $(pgrep -f '^sleep 120$'); do kill "$i"; done
   : > /tmp/openclash_10.log; /etc/init.d/openclash_10 restart >/dev/null 2>&1; started 10 || fail "restart of 10"
}

# ---------------------------------------------------------------------------------------
# a17: instance 2 leaves dnsmasq alone when it changed nothing, but not after a change that was
# cut short, and still repairs an empty resolv file
a17_dnsmasq_of_2() {
   T=a17
   local r=/tmp/resolv.conf.d/resolv.conf.auto f before
   /etc/init.d/openclash stop >/dev/null 2>&1   # instance 1 answers for dnsmasq while it runs
   sleep 3
   nslookup www.apple.com 127.0.0.1 >/dev/null 2>&1 || fail "the VM resolves nothing: no test"
   before=$(pidof dnsmasq)
   /etc/init.d/openclash_2 stop >/dev/null 2>&1; sleep 2
   [ "$(pidof dnsmasq)" = "$before" ] && pass "a stop of 2 that changes nothing keeps dnsmasq" || fail "dnsmasq restarted for nothing"
   # a stop cut short: it deleted a domain file dnsmasq has loaded, and did not get to the restart
   f=$(sed -n 's/^conf-dir=//p' /tmp/etc/dnsmasq.conf.cfg* | head -1); f=${f%%,*}
   echo 'address=/a17.test/192.0.2.17' > "$f/dnsmasq_openclash_2_custom_domain.conf"
   /etc/init.d/dnsmasq restart >/dev/null 2>&1; sleep 2
   nslookup a17.test 127.0.0.1 2>/dev/null | grep -q 192.0.2.17 || fail "dnsmasq did not load $f"
   : > /tmp/a17.trace
   # the stop is killed at its first "uci commit dhcp", right after it deleted the file
   mkdir -p /tmp/a17.bin; printf '#!/bin/sh\n[ "$1 $2 $3" = "-q commit dhcp" ] && { echo cut >> /tmp/a17.trace; kill -9 $PPID; exit; }\nexec /sbin/uci "$@"\n' > /tmp/a17.bin/uci; chmod +x /tmp/a17.bin/uci
   PATH=/tmp/a17.bin:$PATH sh /etc/rc.common /etc/init.d/openclash_2 stop >/dev/null 2>&1
   [ -s /tmp/a17.trace ] && [ ! -e "$f/dnsmasq_openclash_2_custom_domain.conf" ] || fail "the stop was not cut short where the test needs it"
   : > /tmp/openclash_2.log; /etc/init.d/openclash_2 start >/dev/null 2>&1; started 2 || fail "start of 2"
   nslookup a17.test 127.0.0.1 2>/dev/null | grep -q 192.0.2.17 && fail "dnsmasq still serves a domain removed by a stop that was cut short" || pass "the next start drops what a cut-short stop left in dnsmasq"
   : > "$r"; /etc/init.d/dnsmasq restart >/dev/null 2>&1; sleep 2
   nslookup www.apple.com 127.0.0.1 >/dev/null 2>&1 && fail "resolves without a resolv file: no test"
   /etc/init.d/openclash_2 stop >/dev/null 2>&1; sleep 2
   grep -q nameserver "$r" && nslookup www.apple.com 127.0.0.1 >/dev/null 2>&1 && pass "a stop of 2 repairs an empty resolv file" || fail "a stop of 2 leaves the empty resolv file"
   [ ! -e /tmp/lock/openclash_2.dnsmasq ] && pass "no change is left marked as unfinished" || fail "a finished change is still marked as unfinished: the next start restarts dnsmasq for nothing"
   grep -q nameserver "$r" || /etc/init.d/network reload
   rm -rf /tmp/a17.bin
   : > /tmp/openclash.log; : > /tmp/openclash_2.log
   /etc/init.d/openclash start >/dev/null 2>&1; started 1 || fail "start of 1"
   /etc/init.d/openclash_2 start >/dev/null 2>&1; started 2 || fail "start of 2"
}

# ---------------------------------------------------------------------------------------
# a18: a start does not write /etc/config/firewall again when its include is there: fw4 reading the
# half-written section, or a second writer, leaves the router without a firewall
a18_no_rewrite() {
   T=a18
   local n before bad=""
   stamp() { ls -li --full-time /etc/config/firewall 2>/dev/null || { ls -li /etc/config/firewall; date -r /etc/config/firewall +%s; }; }
   sleep 1
   for n in 1 2 10; do
      before=$(stamp); sleep 1
      : > "/tmp/openclash$(sfx "$n").log"; "/etc/init.d/openclash$(sfx "$n")" restart >/dev/null 2>&1; started "$n" || fail "restart of $n"
      [ "$(stamp)" = "$before" ] || bad="$bad $n"
   done
   [ -z "$bad" ] && pass "starts of 1, 2 and 10 leave /etc/config/firewall alone" || fail "a start rewrote /etc/config/firewall: instance$bad"
   uci delete firewall.openclash.path; uci commit firewall
   : > /tmp/openclash.log; /etc/init.d/openclash restart >/dev/null 2>&1; started 1 || fail "restart of 1"
   [ "$(uci -q get firewall.openclash.path)" = /var/etc/openclash.include ] && fw4 print >/dev/null 2>&1 && pass "a start repairs an include without a path" || fail "include without a path not repaired"
}

a19_external_firewall() { # TXE-13749: the rules to this core are someone else's
   T=a19
   local m t out excl
   # left behind by a crash: the instance's own rule and routes do not stop its next start
   set -- $(ids 13); m=$1; t=$2
   /etc/init.d/openclash_13 stop >/dev/null 2>&1
   ip rule add fwmark "$m" lookup "$t"; ip route add local default dev lo table "$t"; ip route add throw 192.0.2.0/24 table "$t"
   : > /tmp/openclash_13.log; /etc/init.d/openclash_13 start >/dev/null 2>&1
   started 13 && pass "13 starts over what a crash left" || fail "13 after a crash: $(grep 'Not Started' /tmp/openclash_13.log | tail -1)"
   # one that an instance from 10 up does not bring itself
   set -- $(ids 20); m=$1; t=$2
   /etc/init.d/openclash_20 stop >/dev/null 2>&1
   uci set openclash_20.config.external_firewall=1; uci commit openclash_20
   ip rule add fwmark "$m" lookup "$t"; ip route add local default dev lo table "$t"
   excl() { nft list set inet fw4 openclash_excl | grep -q '10.40.0.120'; }
   : > /tmp/openclash_20.log; /etc/init.d/openclash_20 start >/dev/null 2>&1
   started 20 || fail "20 with external_firewall: $(tail -2 /tmp/openclash_20.log)"
   out=$(nft list table inet fw4 | grep -E 'oc20_|\[oc20\]')
   [ -z "$out" ] && pass "20 runs and has nothing in the firewall" || fail "20 set rules: $(echo "$out" | head -3)"
   excl && pass "instance 1 leaves its sources alone" || fail "instance 1 takes the sources of 20"
   sleep 3; /etc/init.d/openclash_20 reload firewall >/dev/null 2>&1; fw4 -q reload; sleep 20
   [ -z "$(nft list table inet fw4 | grep -E 'oc20_|\[oc20\]')" ] && excl && pass "the same after a firewall reload" || fail "a firewall reload brought rules of 20"
   /etc/init.d/openclash_20 stop >/dev/null 2>&1
   ip rule | grep -q "lookup $((t))" && ip route show table "$((t))" | grep -q '^local default' && pass "a stop leaves the rule and the route of someone else" || fail "a stop removed the policy rule or the route"
   excl && pass "stopped, its sources are still not instance 1's" || fail "instance 1 took the sources of the stopped 20"
   ip rule del fwmark "$m" lookup "$t"; ip route flush table "$t"
   uci -q delete openclash_20.config.external_firewall; uci commit openclash_20
   : > /tmp/openclash_20.log; /etc/init.d/openclash_20 start >/dev/null 2>&1; started 20
   nft list chain inet fw4 dstnat | grep -q oc20_ && pass "without the option 20 brings its rules again" || fail "20 has no rules after the option went"
   # 2 (fixed numbers) ignores it
   uci set openclash_2.config.external_firewall=1; uci commit openclash_2
   : > /tmp/openclash_2.log; /etc/init.d/openclash_2 restart >/dev/null 2>&1; started 2
   nft list chain inet fw4 dstnat | grep -q oc2_ && pass "instance 2 ignores the option" || fail "instance 2 has no rules"
   uci -q delete openclash_2.config.external_firewall; uci commit openclash_2
}

# ---------------------------------------------------------------------------------------
# r01, r02: the firewall config over many reboots (part reboots); with a package before instance
# numbers above 9 only 1 and 2 run
r01_setup() {
   T=r01
   local n list=2
   if sh "$RS" settings >/dev/null 2>&1; then settings limit 20; list="2 10"; fi
   for n in $list; do
      [ -f "/etc/config/openclash_$n" ] || sh "$RS" add "$n" >/dev/null 2>&1 || fail "add $n"
      configure "$n"; "/etc/init.d/openclash_$n" start >/dev/null 2>&1; started "$n" || fail "start $n"
   done
   sleep 5
   uci show firewall > /etc/r.before
   fw4 print >/dev/null 2>&1 && [ "$(grep -c "openclash.*\.path=" /etc/r.before)" = "$(existing | wc -l)" ] && pass "instances $(echo $(existing)) run, firewall config complete: $(wc -l < /etc/r.before) lines" || fail "setup: $(grep openclash /etc/r.before)"
}
r02_boot() { # after one reboot
   T=r02
   local i=0 i2=0 bad="" moved=""
   # until the starts are over: a core each, or on a package with the boot link fault no more starts
   while [ "$i" -lt 90 ]; do
      if ps w | grep -qE '[o]penclash(_[0-9]+)? (boot|start|restart|reload)'; then i2=0; else i2=$((${i2:-0} + 1)); [ "$i2" -ge 4 ] && [ "$(cut -d. -f1 /proc/uptime)" -gt 25 ] && break; fi
      sleep 1; i=$((i + 1))
   done
   uci show firewall > /tmp/r.after
   # lines lost or changed; a section that only moved was deleted and written again
   sort /etc/r.before > /tmp/r.1; sort /tmp/r.after > /tmp/r.2
   if ! cmp -s /tmp/r.1 /tmp/r.2; then bad="config: $(changed /tmp/r.1 /tmp/r.2 | tr '\n' ' ')"
   elif ! cmp -s /etc/r.before /tmp/r.after; then moved=" (sections were written again)"; fi
   fw4 print >/dev/null 2>&1 || bad="$bad; fw4 does not render"
   nft list chain inet fw4 input >/dev/null 2>&1 || bad="$bad; no firewall loaded"
   [ -z "$bad" ] && pass "firewall config complete$moved, fw4 renders and is loaded; services: $(services | tr '\n' ' ')." || fail "$bad"
}

# ---------------------------------------------------------------------------------------
# a15: instances 2..9 starting together, as after a plain install (part stock)
a15_parallel_start() {
   T=a15
   local n r i bad lost=0 broken=0 rounds=5
   for n in 2 3 4 5 6 7 8 9; do
      [ -f "/etc/config/openclash_$n" ] || sh "$RS" add "$n" >/dev/null 2>&1 || fail "add $n"
      cp /tmp/b.yaml "/etc/openclash_$n/config/b.yaml"
      uci set "openclash_$n.config.config_path=/etc/openclash_$n/config/b.yaml"
      uci -q delete "openclash_$n.config.instance_src_cidr"
      uci add_list "openclash_$n.config.instance_src_cidr=10.40.0.$((100 + n))/32"
      uci set "openclash_$n.config.enable=1"; uci commit "openclash_$n"
   done
   r=0
   while [ "$r" -lt "$rounds" ]; do
      r=$((r + 1))
      for n in 2 3 4 5 6 7 8 9; do "/etc/init.d/openclash_$n" stop >/dev/null 2>&1; uci -q delete "firewall.openclash_$n"; : > "/tmp/openclash_$n.log"; done
      uci commit firewall
      for n in 2 3 4 5 6 7 8 9; do "/etc/init.d/openclash_$n" start >/dev/null 2>&1 & done; wait
      for n in 2 3 4 5 6 7 8 9; do started "$n" 90 || fail "round $r: instance $n did not start"; done
      bad=""
      for n in 2 3 4 5 6 7 8 9; do [ -n "$(uci -q get "firewall.openclash_$n.path")" ] || bad="$bad $n"; done
      [ -z "$bad" ] || { lost=$((lost + 1)); echo "round $r: include incomplete or missing: instance$bad"; }
      fw4 print >/dev/null 2>&1 || { broken=$((broken + 1)); echo "round $r: fw4 cannot render: the next boot or firewall restart has no firewall"; }
   done
   [ "$lost$broken" = 00 ] && pass "$rounds parallel starts of 2..9: every include complete, fw4 renders" || fail "$rounds parallel starts of 2..9: includes lost in $lost, no firewall in $broken"
}
started() { # started <n> [seconds]: the last start of n put its rules in place
   local i=0 f="/tmp/openclash$(sfx "$1").log"
   while [ "$i" -lt "${2:-120}" ]; do
      awk '/OpenClash Start Running/ { ok = 0 } /OpenClash Start Successful/ { ok = 1 } END { exit !ok }' "$f" 2>/dev/null && return 0
      sleep 1; i=$((i + 1))
   done
   return 1
}

# ---------------------------------------------------------------------------------------
# s01-s04: instance 1, the control instance 10 and 31 more, 11..41 (part scale)
MANY=$(seq 10 41)
# client config of instance n: its own exit, 10900 + n
own_exit() { sed "s/port: 10802/port: $((10900 + $1))/" /tmp/b.yaml > "/etc/openclash_$1/config/b.yaml"; }
configure() { # configure <n>: its own exit, client 10.40.0.(100+n), port 53 to its own DNS, enabled
   own_exit "$1"
   uci set "openclash_$1.config.config_path=/etc/openclash_$1/config/b.yaml"
   uci add_list "openclash_$1.config.instance_src_cidr=10.40.0.$((100 + $1))/32"
   uci set "openclash_$1.config.enable_redirect_dns=2"
   uci set "openclash_$1.config.enable=1"
   uci commit "openclash_$1"
}
memory() { # used memory of the router, and the cores' own (not the shared pages of the binary)
   echo "$(free | awk '/^Mem:/ { printf "%d MiB used, %d MiB available of %d MiB", $3 / 1024, $7 / 1024, $2 / 1024 }'), $(for p in $(pidof clash); do cat "/proc/$p/status"; done 2>/dev/null | awk '/^RssAnon:/ { s += $2; n++ } END { printf "%d cores with %d MiB of their own", n, s / 1024 }')"
}
s01_add_many() {
   T=s01
   local n out t0
   echo "memory before: $(memory)"
   settings limit 41
   out=$(sh "$RS" settings 2>&1) && pass "limit 41: the default pool $(echo "$out" | sed -n 's/^fakeip_pool=//p') holds instances 10..41" || fail "settings: $out"
   t0=$(date +%s)
   for n in $MANY; do out=$(sh "$RS" add "$n" 2>&1) && configure "$n" || fail "add $n: $out"; done
   [ "$(existing | wc -l)" = 33 ] && pass "33 instances exist, 32 added in $(($(date +%s) - t0)) s" || fail "$(existing | wc -l) instances"
   echo "ranges: $(opt 10 fakeip_range) ... $(opt 41 fakeip_range), $(for n in $MANY; do opt "$n" fakeip_range; done | sort -u | wc -l) different"
   out=$(sh "$RS" add 42 2>&1) && fail "add 42 accepted" || pass "add 42: $out"
}
whole() { # every instance runs once, and the firewall is complete
   local n c bad="" want
   bad=$(services); [ -z "$bad" ] && pass "each of $(existing | wc -l) instances runs exactly once, under its own service" || fail "$(echo $bad)"
   a09_firewall_of "$T"
   nft list table inet fw4 > /tmp/whole.nft
   want=$(grep -c 'oc10_\|\[oc10\]' /tmp/whole.nft); bad=""
   for n in $(existing | sed 1d); do
      c=$(grep -c "oc${n}_\|\[oc${n}\]" /tmp/whole.nft); [ "$c" = "$want" ] || bad="$bad $n:$c"
      set -- $(ids "$n")
      ip rule show | grep -q "fwmark $1 lookup $2" && ip route show table "$2" | grep -q '^local default dev lo' || bad="$bad $n:no-route"
   done
   [ "$want" -gt 20 ] && [ -z "$bad" ] && pass "every instance from 10 up has the same $want firewall lines, its mark rule and its route" || fail "lines of 10: $want, others:$bad"
}
s02_start_all() {
   T=s02
   local n t0 bad=""
   /etc/init.d/openclash stop >/dev/null 2>&1; : > /tmp/openclash.log
   for n in $MANY; do : > "/tmp/openclash_$n.log"; done
   t0=$(date +%s)
   for n in "" $MANY; do "/etc/init.d/openclash${n:+_$n}" start >/dev/null 2>&1 & done; wait
   echo "start commands returned after $(($(date +%s) - t0)) s"
   for n in 1 $MANY; do started "$n" 300 || bad="$bad $n"; done
   [ -z "$bad" ] && pass "33 instances started at once, all complete after $(($(date +%s) - t0)) s" || fail "did not start:$bad"
   sleep 3
   whole
   echo "memory with 33 instances: $(memory)"
}
s03_after_boot() {
   T=s03
   whole
   echo "memory with 33 instances: $(memory); load $(cat /proc/loadavg)"
}
s04_middle() { # restart 15, 27, 33 and remove 20, 36: no other core changes
   T=s04
   local n before after
   before=$(for n in $(existing); do case "$n" in (15|20|27|33|36) ;; (*) echo "$n:$(core_pid "$n")" ;; esac; done)
   for n in 15 27 33; do : > "/tmp/openclash_$n.log"; "/etc/init.d/openclash_$n" restart >/dev/null 2>&1; done
   for n in 20 36; do sh "$RS" remove "$n" >/dev/null 2>&1 || fail "remove $n"; done
   for n in 15 27 33; do started "$n" || fail "restart $n"; done
   sleep 3
   after=$(for n in $(existing); do case "$n" in (15|27|33) ;; (*) echo "$n:$(core_pid "$n")" ;; esac; done)
   [ "$(echo "$before" | wc -l)" = 28 ] && [ "$before" = "$after" ] && pass "15, 27, 33 restarted, 20 and 36 removed: the other 28 cores keep their process ids" || fail "others: $(echo $before) -> $(echo $after)"
   whole
}

s05_fw4_reload() { # as when WAN comes up: until every instance has all its rules again
   T=s05
   local n t0 before now i=0 pids
   lines_of_all() { nft list table inet fw4 | awk '{ while (match($0, /oc[0-9]+_|\[oc[0-9]+\]/)) { k = substr($0, RSTART, RLENGTH); gsub(/[^0-9]/, "", k); c[k]++; $0 = substr($0, RSTART + RLENGTH) } } /openclash_mangle|openclash_excl/ { c[1]++ } END { for (k in c) print k ":" c[k] }' | sort -n; }
   before=$(lines_of_all); pids=$(pidof clash)
   t0=$(date +%s)
   fw4 -q reload >/dev/null 2>&1 || fail "fw4 reload failed"
   [ "$(lines_of_all)" != "$before" ] || fail "the reload wiped no rules: no test"
   echo "fw4 reload returned after $(($(date +%s) - t0)) s"
   while [ "$i" -lt 200 ]; do now=$(lines_of_all); [ "$now" = "$before" ] && break; sleep 1; i=$(($(date +%s) - t0)); done
   [ "$now" = "$before" ] && [ "$(pidof clash)" = "$pids" ] && pass "every instance has all its rules $(($(date +%s) - t0)) s after a full fw4 reload, same cores" || fail "after $i s: $(echo $now)"
   sleep 5; whole
}

# ---------------------------------------------------------------------------------------
# u01, u02: an in-app update with instances from 10 up (part update)
u_state() {
   md5sum /etc/config/openclash /etc/config/openclash_[0-9]* /etc/config/openclash_instances
   find /etc/openclash_[0-9]*/config /etc/openclash_[0-9]*/custom -type f -exec md5sum {} + | sort -k2
   ls /etc/rc.d | grep openclash
   numbers
}
u01_setup() { # 2, 10, 13, 20, 21 with numbers from changed settings; 13 disabled, 21 not started at boot
   T=u01
   local n out
   settings limit 30; settings port_base 21000; settings mark_base 0x5000
   for n in 2 10 13 20 21; do
      out=$(sh "$RS" add "$n" 2>&1) || { fail "add $n: $out"; continue; }
      if [ "$n" = 2 ]; then
         cp /tmp/b.yaml /etc/openclash_2/config/b.yaml
         uci set openclash_2.config.config_path=/etc/openclash_2/config/b.yaml
         uci add_list openclash_2.config.instance_src_cidr=10.40.0.102/32
         uci set openclash_2.config.enable_redirect_dns=2; uci set openclash_2.config.enable=1; uci commit openclash_2
      else configure "$n"; fi
   done
   uci set openclash_13.config.enable=0; uci commit openclash_13
   for n in 2 10 20 21; do "/etc/init.d/openclash_$n" start >/dev/null 2>&1; started "$n" || fail "start $n"; done
   /etc/init.d/openclash_21 disable
   [ "$(opt 20 http_port) $(opt 20 instance_fwmark)" = "21100 0x500a" ] && [ "$(pidof clash | wc -w)" = 5 ] && pass "1, 2, 10, 20, 21 run; 13 disabled; 21 without boot link" || fail "setup: $(opt 20 http_port) $(opt 20 instance_fwmark), $(pidof clash | wc -w) cores"
   sleep 5
   u_state > /etc/u.before
}
u02_update() { # the updater of the installed package, with curl answering from /tmp/oc-new.ipk (version $NEWVER)
   T=u02
   local S=/tmp/curl-stub i=0 v bad="" n
   v=$(opkg status luci-app-openclash | sed -n 's/^Version: //p')
   NEWVER=$(tar -xzOf /tmp/oc-new.ipk ./control.tar.gz | tar -xzO ./control | sed -n 's/^Version: //p')
   rm -rf "$S"; mkdir -p "$S/bin"; cp /root/rel-tests/release/curl-stub.sh "$S/bin/curl"; chmod +x "$S/bin/curl"
   echo "$(sha256sum /tmp/oc-new.ipk | cut -d' ' -f1)  luci-app-openclash_${NEWVER}_all.ipk" > "$S/sums"
   : > /tmp/openclash.log
   PATH="$S/bin:$PATH" STUB_LOG="$S/log" STUB_VER="$NEWVER" STUB_PKG=/tmp/oc-new.ipk STUB_SUMS="$S/sums" bash /usr/share/openclash/openclash_update.sh plugin_update >/dev/null 2>&1
   while [ "$i" -lt 180 ]; do
      [ "$(opkg status luci-app-openclash | sed -n 's/^Version: //p')" = "$NEWVER" ] && ! ubus call service list '{"name":"openclash_update"}' | grep -q '"running": true' && break
      sleep 2; i=$((i + 2))
   done
   n=$(opkg status luci-app-openclash | sed -n 's/^Version: //p')
   [ "$n" = "$NEWVER" ] && [ "$n" != "$v" ] && pass "updated in the app: $v -> $n" || fail "version $n, wanted $NEWVER: $(grep -i 'error\|fail' /tmp/openclash.log | tail -3)"
   for n in 1 2 10 20 21; do started "$n" 180 || bad="$bad $n"; done
   sleep 20
   [ -z "$bad" ] && pass "1, 2, 10, 20, 21 run again" || fail "down after the update:$bad"
   u_state > /tmp/u.after
   [ -s /etc/u.before ] && cmp -s /etc/u.before /tmp/u.after && pass "same settings, UCI files, configs, boot links and numbers: $(wc -l < /tmp/u.after) lines" || fail "changed: $(changed /etc/u.before /tmp/u.after)"
   bad=$(services); [ -z "$bad" ] && [ -z "$(core_pid 13)" ] && pass "each enabled instance runs once, 13 stays off" || fail "$(echo $bad) 13:$(core_pid 13)"
   a09_firewall_of u02
   rm -rf "$S"
}
u03_boot() { # after the reboot: 21 has no boot link, so it stays down; the others run
   T=u03
   local n bad=""
   for n in 1 2 10 20; do [ "$(core_pid "$n" | wc -w)" = 1 ] || bad="$bad $n"; done
   [ -z "$bad" ] && [ -z "$(core_pid 13)$(core_pid 21)" ] && [ "$(pidof clash | wc -w)" = 4 ] && pass "1, 2, 10, 20 start at boot, 13 and 21 do not, as before the update" || fail "autostart: down$bad, 13:$(core_pid 13) 21:$(core_pid 21)"
}

for t in "$@"; do "$t"; done
case "$1" in [arsu][0-9]*) echo "DONE failures=$FAILS" ;; esac
