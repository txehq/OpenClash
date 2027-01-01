#!/bin/bash
# Helpers of one.sh, build-office.sh and the operations (TXE-13741), inside the test container.
. /src/vm/inside/common.sh
OFF=/src/vm/office
export PATH="$OFF/inside:$PATH"
mono() { python3 -c 'import time; print(time.monotonic())'; }

office_net_up() {
   "$OFF/inside/net-up.sh" >/dev/null || return 1
   pgrep -f "python3 $OFF/inside/world.py" >/dev/null || setsid python3 "$OFF/inside/world.py" > /work/world.log 2>&1 < /dev/null &
   for i in $(seq 1 20); do curl -s -m 2 http://203.0.113.200/ >/dev/null && return 0; sleep 0.5; done
   echo "the test internet did not start"; cat /work/world.log; return 1
}

# office_ready [seconds]: wait until every client has a lease and reaches its exit, through the
# whole DNS chain, and the containers and the VPN answer; prints what is missing if they do not
office_ready() {
   local end=$((SECONDS + ${1:-180})) miss
   while :; do
      miss=""
      for c in printer laptop lab; do dhcp.sh $c >/dev/null || miss="$miss lease:$c"; done
      ip netns exec laptop dig @192.0.2.1 +time=1 +tries=1 +short whoami.test | grep -q '^198\.18\.' || miss="$miss dns"
      for u in 203.0.113.200/=201 203.0.113.140/=129 192.0.2.1:8085/=docker-web 192.0.2.1:8088/=nginx 192.0.2.1/office.txt=uhttpd; do
         ip netns exec laptop curl -s -m 3 "http://${u%=*}" | grep -q "${u##*=}\b" || miss="$miss ${u%=*}"
      done
      [ -z "$miss" ] && return 0
      [ "$SECONDS" -ge "$end" ] && { echo "not ready:$miss"; return 1; }
      sleep 2
   done
}

# core_ready <instance> [seconds]: the last start of an instance has finished, firewall rules included
core_ready() {
   local log=/tmp/openclash.log; [ "$1" = 1 ] || log=/tmp/openclash_$1.log
   for i in $(seq 1 "${2:-120}"); do
      vm "awk '/OpenClash Start Running|OpenClash Stoping/ { ok = 0 } /OpenClash Start Successful/ { ok = 1 } END { exit !ok }' $log" 2>/dev/null && return 0
      sleep 1
   done
   echo "instance $1 did not finish its start:"; vm "grep -v level= $log | tail -n 8"; return 1
}

# --- for operations ---------------------------------------------------------------------------
# allow "<category> <item>" "<reason>": a change this operation is meant to make; * matches anything
# want  "<category> <item>" "<reason>": self-tests: a change that must be found
allow() { printf '%s\t%s\n' "$1" "$2" >> "$OUT/allow"; }
# known "<category> <item>" "<ticket> <reason>": a recorded failure, which must still be found
known() { printf '%s\t%s\n' "$1" "$2" >> "$OUT/known"; }
# sometimes: the same for what was seen in some runs and not in others
sometimes() { printf '%s\t%s\tsometimes\n' "$1" "$2" >> "$OUT/known"; }
want() { printf '%s\t%s\n' "$1" "$2" >> "$OUT/want"; }

# on_router <seconds> <command>: run detached from ssh, print its output, return its status. Its files
# are in $ROUTER_TMP on the router
ROUTER_TMP=/tmp
on_router() {
   local out=$ROUTER_TMP/office-op.out sh=$ROUTER_TMP/office-op.sh
   vm "cat > $sh; rm -f $out $out.rc; setsid sh -c 'sh $sh > $out 2>&1; echo \$? > $out.rc' < /dev/null > /dev/null 2>&1 &" <<< "$2"
   for i in $(seq 1 "$1"); do
      vm "[ -s $out.rc ]" 2>/dev/null && { vm "cat $out"; return "$(vm "cat $out.rc")"; }
      sleep 1
   done
   vm "cat $out"; echo "TIMEOUT after $1 s"; return 124
}

# put_package <ipk> <path on the router>
put_package() { vm "cat > $2" < "$1"; }
# hot_install <ipk>: the way docs/multi-instance.md gives to install or upgrade a running router
hot_install() {
   put_package "$1" /tmp/office-pkg.ipk
   vm "tar -xzOf /tmp/office-pkg.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh"
   on_router 300 "sh /tmp/oc-hot.sh /tmp/office-pkg.ipk"
}
# the package's own version and code, which an install, upgrade or rollback is meant to change. A
# file under /etc/openclash that existed is the user's: it may not change
allow_package_files() {
   allow "package luci-app-openclash" "the package itself"
   allow "file /etc/init.d/openclash" "the package's code"
   allow "file /etc/openclash/*: new: *" "a file the package brings"
}
# what the released v0.48.002_p1 is known to do; an entry goes when a fix is in the package under test
known_web_restart() {
   local why="TXE-13741 a package install restarts uhttpd and nginx's workers"
   for p in "process uhttpd/instance1" "process nginx/instance1 workers" "broken http to nginx" "broken http to uhttpd"; do known "$p" "$why"; done
}
known_nginx_files() { known "file /etc/nginx/conf.d/openclash.*: new: *" "TXE-13741 an install, of stock too, adds the dashboard to nginx (the office image got nginx after OpenClash)"; }
known_dnsmasq_restart() { known "process dnsmasq/*" "TXE-13739 starting or stopping any instance restarts dnsmasq"; }
known_instance2_boot() {
   local why="TXE-13739 at boot instance 2's script acts as instance 1"
   for p in "clash openclash_2 *" "listener *: gone (was: clash)" "nft inet fw4 * oc2_*" "nft inet fw4 chain *: *penclash*" \
      "nft inet fw4 chain *: *OpenClash*" "nft inet fw4 set openclash_excl: removed: *" "route IPv4 table 355 *" "policy-rule IPv4 priority 998"; do known "$p" "$why"; done
   sometimes "config firewall.openclash.path: gone*" "TXE-13741 seen in 1 of 16 reboots, in none of 6 with stock; cause not known"
}
# clients lose Clash: for how long, or for good, is in the printed lines
known_clash_away() {
   for p in "gap new connections through Clash" "gap tcp of the static lease through Clash" "gap tcp through Clash" "gap udp through Clash" \
      "broken new connections through Clash" "broken tcp of the static lease through Clash" "broken tcp through Clash" "dns answers to the probe *"; do known "$p" "$1"; done
}
# instance 1 is off at the end: known_clash_off <ticket and reason>
known_clash_off() {
   known_clash_away "$1"
   for p in "dns * whoami.test A*" "exit *" "clash openclash *" "config openclash.config.enable: *-> '0'" "process openclash/*" \
      "process openclash-watchdog/*" "process dnsmasq/*" "listener *: gone (was: clash)" "nft inet fw4 chain *: *penclash*" \
      "nft inet fw4 chain *: *OpenClash*" "nft inet fw4 chain openclash*" "nft inet fw4 set china_ip_route*: gone*" "nft inet fw4 set lan_ac_*: gone*" "nft inet fw4 set localnetwork: gone*" \
      "policy-rule IPv4 priority 999: gone*" "route IPv4 table 354 *"; do known "$p" "$1"; done
}
# all that is instance 1's own, for operations that remove OpenClash. What its clients lose by that
# is not allowed here, and is reported
allow_openclash_gone() {
   local why="OpenClash's own"
   for p in "package luci-app-openclash" "config openclash.*" "config firewall.openclash*" "config ucitrack.@openclash*" "file /etc/init.d/openclash" \
      "file /etc/rc.d/*openclash" "file /etc/openclash/*" "process openclash/*" "process openclash-watchdog/*" "clash *" "nft inet fw4 chain openclash*: gone*" "nft inet fw4 set china_ip_route*: gone*" "nft inet fw4 set lan_ac_*: gone*" "nft inet fw4 set localnetwork: gone*" \
      "nft inet fw4 chain *: removed: *penclash*" "nft inet fw4 chain *: removed: *OpenClash*" "policy-rule IPv4 priority *: *\"354\"*" "route IPv4 table 354 *" \
      "listener *:7874" "listener *:7890" "listener *:7891" "listener *:7892" "listener *:7893" "listener *:7895" "listener *:9090"; do
      allow "$p" "$why"
   done
}
# instance2_add / instance2_allow: an extra instance for a range no client of the office is in
instance2_add() {
   vm "cat > /tmp/office-i2.yaml" < "$OFF/router/clash.yaml"
   on_router 60 'set -e
      sh /usr/share/openclash/openclash_instance.sh add 2
      cp /tmp/office-i2.yaml /etc/openclash_2/config/office.yaml
      uci set openclash_2.config.config_path=/etc/openclash_2/config/office.yaml
      uci add_list openclash_2.config.instance_src_cidr=203.0.113.96/27
      uci set openclash_2.config.enable=1
      uci commit openclash_2
      /etc/init.d/openclash_2 enable' || return 1
   on_router 120 "/etc/init.d/openclash_2 start" && core_ready 2
}
instance2_allow() {
   local why="instance 2's own"
   for p in "config openclash_2.*" "config firewall.openclash_2*" "file /etc/openclash_2/*" "file /etc/init.d/openclash_2" "file /etc/rc.d/*openclash_2" \
      "process openclash_2/*" "process openclash_2-watchdog/*" "nft inet fw4 * oc2_*" "clash openclash_2 *" "listener *:7974" "listener *:7990" \
      "listener *:7991" "listener *:7992" "listener *:7993" "listener *:7995" "listener *:9190" "policy-rule IPv4 priority *: *\"355\"*" "route IPv4 table 355 *" \
      "nft inet fw4 chain *: added: *oc2*" "nft inet fw4 chain *: removed: *oc2*"; do
      allow "$p" "$why"
   done
   why="instance 1 leaves instance 2's range alone (docs/multi-instance.md)"
   allow "nft inet fw4 set openclash_excl*" "$why"
   allow "nft inet fw4 chain *: n* leaves out the other instances' sources: *" "$why"
   allow "nft inet fw4 chain *: added: ip* saddr @openclash_excl* counter return comment \"OpenClash Instance Exclusion\"" "$why"
   allow "nft inet fw4 chain *: removed: ip* saddr @openclash_excl* counter return comment \"OpenClash Instance Exclusion\"" "$why"
}

# next_version <ipk> <out>: the same package under a higher version, for an upgrade to install
next_version() {
   local t; t=$(mktemp -d)
   tar -xzf "$1" -C "$t" && mkdir "$t/c" && tar -xzf "$t/control.tar.gz" -C "$t/c" &&
   sed -i -E 's/^(Version: .*_p)([0-9]+)$/\199/' "$t/c/control" && grep '^Version: .*_p99$' "$t/c/control" &&
   tar -czf "$t/control.tar.gz" -C "$t/c" . && rm -rf "$t/c" && tar -czf "$2" -C "$t" . && rm -rf "$t"
}
# hot_install_killed <ipk> [power|opkg]: start the hot install and kill it, or the router's power, while
# opkg unpacks: the package's old files are being replaced. Fails if it finished before the kill. With "opkg" it
# is plain opkg instead of our helper
hot_install_killed() {
   put_package "$1" /tmp/office-pkg.ipk
   vm "tar -xzOf /tmp/office-pkg.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh; sync"
   vm "cat > /tmp/office-kill.sh" <<'E2'
f=/usr/share/openclash/openclash_update.sh; was=$(ls -i $f)
if [ "$1" = opkg ]; then setsid opkg install --force-reinstall /tmp/office-pkg.ipk > /tmp/office-hot.out 2>&1 < /dev/null &
else setsid sh /tmp/oc-hot.sh /tmp/office-pkg.ipk > /tmp/office-hot.out 2>&1 < /dev/null & fi
i=0
# half-way: one of the package's scripts is gone or written anew
while [ "$i" -lt 3000 ] && [ "$(ls -i $f 2>/dev/null)" = "$was" ]; do sleep 0.02; i=$((i + 1)); done
[ "$1" = power ] && { echo cut > /tmp/office-cut; sleep 60; exit 1; }
killall -9 opkg; pkill -9 -f /tmp/oc-hot.sh
echo "killed after $i polls"; cat /tmp/office-hot.out
! grep -qE 'hot install: done|^Configuring ' /tmp/office-hot.out
E2
   if [ "${2:-}" = power ]; then
      vm "setsid sh /tmp/office-kill.sh power > /dev/null 2>&1 < /dev/null &"
      for i in $(seq 1 300); do vm "[ -f /tmp/office-cut ]" 2>/dev/null && break; sleep 0.1; done
      kill -9 "$(cat "$IMG.pid")"; echo "power cut"; sleep 1; rm -f "$IMG.pid"
   else on_router 90 "sh /tmp/office-kill.sh ${2:-}"; fi
}
reboot_router() {
   local id; id=$(vm "cat /proc/sys/kernel/random/boot_id")
   vm "reboot" || true
   for i in $(seq 1 120); do sleep 1; [ "$(vm "cat /proc/sys/kernel/random/boot_id" 2>/dev/null || echo "$id")" != "$id" ] && break; done
   office_ready 240 && core_ready 1
}
# what every reboot does, with or without us
allow_reboot() {
   allow "process *" "a reboot starts every process again"
   # ends in " s": a gap that "had not come back at the end" is not allowed
   allow "gap *: * s without an answer, from +* s" "the router is away while it boots"
   allow "broken *" "the router is away while it boots"
   allow "dns *: NOERROR A 198.18.* -> NOERROR A 198.18.*" "Clash hands out its fake IPs anew"
   allow "dns answers to the probe dns through AdGuard Home, mosdns and Clash: *" "Clash hands out its fake IPs anew"
}
