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
      for c in printer laptop lab visitor ${OFFICE_ANNEX:+annex}; do dhcp.sh $c >/dev/null || miss="$miss lease:$c"; done
      ip netns exec laptop dig @192.0.2.1 +time=1 +tries=1 +short whoami.test | grep -q '^198\.18\.' || miss="$miss dns"
      for u in 203.0.113.200/=201 203.0.113.140/=129 203.0.113.233/=225 192.0.2.1:8085/=docker-web 192.0.2.1:8088/=nginx 192.0.2.1/office.txt=uhttpd; do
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
# What an operation declares, and what may excuse what, is checked by compare.py (its header has the
# rules). prepare and op run under "set -e": the first command that fails ends them, and fails the run.
#
# proves <name>...: the evidence this operation has to give, in order. One without it is refused; a
#   self-test needs none, because its change has to be found
# prove <name> <command...>: gives it: the command has to succeed, and what it prints is the evidence.
#   The helpers below do this for what they do; each says which name
# allow "<category> <item>" "<reason>": a change this operation is meant to make
# known "<category> <item>: <what changed>" "<ticket> <reason>" [<count>|<least>-<most>]: a recorded
#   failure, which must still be found, as often as that (once without a count)
# sometimes: the same for what was seen in some runs and not in others: 0-1
# want  "<category> <item>" "<reason>": self-tests: a change that must be found
proves() { printf '%s\n' "$@" >> "$OUT/proves"; }
proven() { printf '%s\t%s\n' "$1" "$(tr '\n\t' '  ' <<< "$2")" >> "$OUT/proof"; echo "proof: $1: $2"; }
prove() {
   local n=$1 e; shift
   e=$("$@") && [ -n "$e" ] || { echo "no proof of \"$n\": $* failed or printed nothing: $e"; return 1; }
   proven "$n" "$e"
}
allow() { printf '%s\t%s\n' "$1" "$2" >> "$OUT/allow"; }
known() { printf '%s\t%s\t%s\n' "$1" "$2" "${3:-}" >> "$OUT/known"; }
sometimes() { known "$1" "$2" sometimes; }
want() { printf '%s\t%s\n' "$1" "$2" >> "$OUT/want"; }
# away <from> <evidence>: the router was away from then (mono) until now. Counts only with "rebooted"
away() { printf '%s\t%s\t%s\n' "$1" "$(mono)" "$2" >> "$OUT/away"; }

boot_id() { vm "cat /proc/sys/kernel/random/boot_id"; }

# on_router <seconds> <command>: run detached from ssh, print its output, return its status. Each
# call has files of its own, in $ROUTER_TMP on the router. Returns 124 when the command did not end
# in time, 125 when it could not be started or its output not be read, 126 when the router restarted,
# 127 when the command uses something the router does not have
ROUTER_TMP=/tmp
on_router() {
   local f boot got out rc="" i
   f=$ROUTER_TMP/office-op.$(date +%s%N)-$BASHPID-$RANDOM
   boot=$(boot_id) && [ -n "$boot" ] || { echo "the router does not answer: not started"; return 125; }
   got=$(vm "cat > $f.sh && [ -s $f.sh ] && { setsid sh -c 'sh $f.sh > $f.out 2>&1; echo \$? > $f.tmp; mv $f.tmp $f.rc' < /dev/null > /dev/null 2>&1 & echo started; }" <<< "$2") &&
      [ "$got" = started ] || { echo "could not start the command on the router: $got"; return 125; }
   for i in $(seq 1 "$1"); do
      # one line: the status once there is one, else the boot id. ssh may fail for a moment
      got=$(vm "cat $f.rc 2>/dev/null || cat /proc/sys/kernel/random/boot_id" 2>/dev/null) || got=""
      case "$got" in
         ''|"$boot") ;;
         *[!0-9]*) echo "the router restarted while the command ran"; return 126 ;;
         *) rc=$got; break ;;
      esac
      sleep 1
   done
   out=$(vm "cat $f.out") || { echo "could not read the command's output"; return 125; }
   [ -z "$out" ] || echo "$out"
   [ -n "$rc" ] || { echo "TIMEOUT after $1 s"; return 124; }
   # a command of ours that the router does not have did nothing, whatever the status says
   ! grep -qE 'office-op\.[^ ]*: (line )?[0-9]+: .*not found' <<< "$out" || { echo "the router lacks a command"; return 127; }
   return "$rc"
}
# reports <command...>: for a command that is known to end with an error: its status and its last
# line become "operation reported: rc=<status>: <line>", which has to be a known failure. A
# timeout, a lost router or a command that was not started stays a failure of the operation
reports() {
   local rc=0 out
   out=$("$@") || rc=$?
   echo "$out"
   case "$rc" in
      0) ;;
      124|125|126|127|255) return "$rc" ;;
      *) printf '%s\t%s\n' "$rc" "$(sed '/^ *$/d' <<< "$out" | tail -1 | tr '\t' ' ')" >> "$OUT/reported" ;;
   esac
}

# put_package <ipk> <path on the router>
put_package() { vm "cat > $2 && [ -s $2 ]" < "$1"; }
# ipk_field <ipk> <field>; ipk_sha <ipk> <path in the package>
ipk_field() { tar -xzOf "$1" ./control.tar.gz | tar -xzO ./control | sed -n "s/^$2: //p"; }
ipk_sha() { tar -xzOf "$1" ./data.tar.gz | tar -xzO "./$2" | sha256sum | cut -d' ' -f1; }
# opkg's record of the package: version, state, time of the installation. Read from its file,
# because opkg itself refuses while another opkg holds its lock
PKG_RECORD='awk "/^Package: /{p = \$2 == \"luci-app-openclash\"} p && /^(Version|Status|Installed-Time): /{sub(/^[^:]*: /, \"\"); printf \"%s \", \$0}" /usr/lib/opkg/status'
# a file every version of the package has, and that differs between them
PKG_FILE=usr/share/openclash/openclash_update.sh

# install_with <ipk> <command...>: run the command, which installs the package. Proves "installed":
# opkg has a new record of this version, and the package's file is on the router
install_with() {
   local ipk=$1 was now sum; shift
   was=$(vm "$PKG_RECORD") || return 125
   "$@" || return
   now=$(vm "$PKG_RECORD") && sum=$(vm "sha256sum /$PKG_FILE | cut -d' ' -f1") || return 125
   [ "$was" != "$now" ] && [[ "$now" == "$(ipk_field "$ipk" Version) install "*" installed "* ]] && [ "$sum" = "$(ipk_sha "$ipk" "$PKG_FILE")" ] ||
      { echo "not installed: opkg had \"$was\", has \"$now\"; $PKG_FILE is $sum"; return 1; }
   proven installed "$was -> $now"
}
# hot_helper <ipk> <path>: the hot install helper of a package, at a path on the router
hot_helper() {
   tar -xzOf "$1" ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /work/oc-hot.sh && put_package /work/oc-hot.sh "$2"
}
# hot_install <ipk>: the way docs/multi-instance.md gives to install or upgrade a running router.
# Proves "installed"
hot_install() {
   put_package "$1" "$ROUTER_TMP/office-pkg.ipk" && hot_helper "$1" "$ROUTER_TMP/oc-hot.sh" &&
   install_with "$1" on_router 300 "sh $ROUTER_TMP/oc-hot.sh $ROUTER_TMP/office-pkg.ipk"
}
# opkg_install <ipk> [opkg option]: plain opkg. Proves "installed"
opkg_install() {
   put_package "$1" "$ROUTER_TMP/office-pkg.ipk" && install_with "$1" on_router 300 "opkg install ${2:---force-reinstall} $ROUTER_TMP/office-pkg.ipk"
}
# package_remove: opkg remove. Proves "removed"
package_remove() {
   local was; was=$(vm "$PKG_RECORD") && [ -n "$was" ] || return 1
   on_router 120 "opkg remove luci-app-openclash" && prove removed vm "[ -z \"\$($PKG_RECORD)\" ] && [ ! -e /$PKG_FILE ] && echo 'opkg had $was, has no record of it'"
}

# fill_disk <mount point> <file> <KiB to leave>: proves "disk-full"; free_disk <mount point> <file>:
# proves "disk-freed": the file was there until then, and its space is free again
disk_free() {
   local got; got=$(vm "got=\$(df -k $1) && echo \"\$got\" | awk 'NR == 2 { print \$4 }'") && [[ "$got" =~ ^[0-9]+$ ]] && echo "$got" || { echo "cannot read the free space of $1" >&2; return 125; }
}
fill_disk() {
   local count="" free
   [ "$3" = 0 ] || { free=$(disk_free "$1") && count="count=$((free - $3))"; } || return 125
   # without a count dd ends at the full disk, with an error that is meant
   on_router 120 "dd if=/dev/zero of=$2 bs=1k $count 2>/dev/null; sync; [ -s $2 ]" || return
   free=$(disk_free "$1") || return 125
   [ "$free" -le $(($3 + 64)) ] || { echo "$1 is not full: $free KiB free"; return 1; }
   proven disk-full "$1 has $free KiB free"
}
free_disk() {
   local was size now
   was=$(disk_free "$1") && size=$(vm "[ -s $2 ] && ls -l $2 | awk '{ print int(\$5 / 1024) }'") && [[ "$size" =~ ^[1-9][0-9]*$ ]] || { echo "$2 is not there any more"; return 1; }
   vm "rm $2 && sync" && now=$(disk_free "$1") || return 125
   [ "$now" -ge $((was + size * 9 / 10)) ] || { echo "$1 is still full: $was KiB free before $size KiB were removed, $now after"; return 1; }
   proven disk-freed "$1 had $was KiB free until now, has $now"
}

# --- instances
# cores_of <instance>: "pid <pid> started <time>" of each of its cores; fails only when it cannot look
cores_of() {
   local home=/etc/openclash; [ "$1" = 1 ] || home=/etc/openclash_$1
   # not "pgrep -f", which finds the shell that runs it too
   vm "for p in \$(pidof clash); do
      case \"\$(tr '\\0' ' ' < /proc/\$p/cmdline)\" in *\" -d $home \"*) read -r s < /proc/\$p/stat; set -- \${s##*) }; shift 19; echo \"pid \$p started \$1\" ;; esac; done"
}
# core_of <instance>: the same; fails when there is not exactly one
core_of() {
   local got; got=$(cores_of "$1") && [[ "$got" =~ ^pid\ [0-9]+\ started\ [0-9]+$ ]] && echo "$got"
}
# core_answers <instance>: its API does
core_answers() {
   local u=openclash; [ "$1" = 1 ] || u=openclash_$1
   vm "curl -sf -m 3 -o /dev/null -H \"Authorization: Bearer \$(uci -q get $u.config.dashboard_password)\" http://127.0.0.1:\$(uci -q get $u.config.cn_port)/version"
}
# core_replaced <instance> <core_of before> [seconds]: wait for another core that answers; prints both
core_replaced() {
   local now i
   [ -n "$2" ] || return 1
   for i in $(seq 1 "${3:-60}"); do
      now=$(core_of "$1" 2>/dev/null) && [ -n "$now" ] && [ "$now" != "$2" ] && core_answers "$1" && { echo "core of instance $1: $2 -> $now"; return 0; }
      sleep 1
   done
   echo "the core of instance $1 was not replaced: was $2, is ${now:-gone}" >&2; return 1
}
# instance2_add: an extra instance for a range no client of the office is in. Proves "instance-added". With
# OFFICE_ANNEX it serves the annex, leaves through exit-B, and has a fake-IP range behind those of 31 engineers:
# its usual one is where theirs begin, and then it does not start (ops/eng-i2-added)
instance2_add() {
   local net=203.0.113.96/27 own=:
   [ -z "${OFFICE_ANNEX:-}" ] || { net=192.0.2.64/28; own="sed -i 's/exit-A, exit-B/exit-B, exit-A/' /tmp/office-i2.yaml; uci set openclash_2.config.fakeip_range=198.19.248.1/21"; }
   if vm "[ -e /etc/config/openclash_2 ]"; then echo "instance 2 exists"; return 1; fi
   vm "cat > /tmp/office-i2.yaml" < "$OFF/router/clash.yaml" &&
   on_router 60 'set -e
      sh /usr/share/openclash/openclash_instance.sh add 2
      '"$own"'
      cp /tmp/office-i2.yaml /etc/openclash_2/config/office.yaml
      uci set openclash_2.config.config_path=/etc/openclash_2/config/office.yaml
      uci add_list openclash_2.config.instance_src_cidr='"$net"'
      uci set openclash_2.config.enable=1
      uci commit openclash_2
      /etc/init.d/openclash_2 enable' &&
   on_router 120 "/etc/init.d/openclash_2 start" && core_ready 2 && core_answers 2 && prove instance-added core_of 2
}
# instance2_restart: proves "instance-restarted"
instance2_restart() {
   local was; was=$(core_of 2) && on_router 120 "/etc/init.d/openclash_2 restart" && sleep 5 && core_ready 2 &&
   prove instance-restarted core_replaced 2 "$was"
}
# instance2_remove: proves "instance-removed"
instance2_remove() {
   local was left; was=$(core_of 2) &&
   on_router 120 "/etc/init.d/openclash_2 stop && sh /usr/share/openclash/openclash_instance.sh remove 2" || return
   left=$(cores_of 2) || return 125
   [ -z "$left" ] || { echo "a core of instance 2 still runs: $left"; return 1; }
   prove instance-removed vm "[ ! -e /etc/config/openclash_2 ] && [ ! -e /etc/openclash_2 ] && echo 'the core ($was), the settings and the files are gone'"
}

# --- the router restarts
# reboot_router: proves "rebooted"
reboot_router() {
   local was from got; was=$(boot_id) && [ -n "$was" ] || { echo "no boot id before the reboot"; return 1; }
   from=$(mono)
   got=$(vm "{ setsid sh -c 'sleep 1; reboot' < /dev/null > /dev/null 2>&1 & echo started; }") && [ "$got" = started ] || { echo "the reboot was not started: $got"; return 125; }
   router_back "$was" "$from"
}
# router_back <boot id before> <since when it is away>: wait for another boot of the router, and for
# the office and instance 1 on it. Proves "rebooted", and excuses the interruption from <since> to now
router_back() {
   local now="" i
   for i in $(seq 1 180); do
      now=$(boot_id 2>/dev/null) && [ -n "$now" ] && [ "$now" != "$1" ] && break
      now=""; sleep 1
   done
   [ -n "$now" ] || { echo "the router did not restart: no boot id other than $1"; return 1; }
   office_ready 240 && core_ready 1 || return 1
   [ "$(boot_id)" = "$now" ] || { echo "the router restarted once more after boot $now"; return 1; }
   away "$2" "the router restarted: boot $1 -> $now" && proven rebooted "boot id $1 -> $now"
}
# what every reboot does, with or without us. All else has to be back as it was; the interruption of
# the traffic is excused by reboot_router's proof, for as long as the router was away
allow_reboot() {
   allow_replaced "*" "a reboot starts every process again"
   allow "dns *: NOERROR A 198.18.<n> -> NOERROR A 198.18.<n>" "Clash hands out its fake IPs anew"
   allow "sysctl net.ipv4.tcp_fastopen_key: *" "the kernel makes a new one at every boot"
   allow_fw4_made "the rules are made at every boot"
   known_offloaded 30 90   # from the start of the network until Clash has its rules
}

# --- an upgrade cut off half-way
# next_version <ipk> <out>: the same package under a higher version, for an upgrade to install
next_version() {
   local t; t=$(mktemp -d) && [ -d "$t" ] || return 1
   tar -xzf "$1" -C "$t" && mkdir "$t/c" && tar -xzf "$t/control.tar.gz" -C "$t/c" &&
   sed -i -E 's/^(Version: .*_p)([0-9]+)$/\199/' "$t/c/control" && grep '^Version: .*_p99$' "$t/c/control" &&
   tar -czf "$t/control.tar.gz" -C "$t/c" . && rm -rf "$t/c" && tar -czf "$2" -C "$t" . && rm -rf "$t"
}
# install_stopped <ipk> [opkg]: start the hot install (or plain opkg) and stop opkg where it stands
# as soon as it replaces the package's files and its database is whole. Prints the evidence. Fails when
# opkg never got there, or had finished
install_stopped() {
   put_package "$1" /tmp/office-pkg.ipk || return
   if [ "${2:-}" = opkg ]; then vm "echo 'exec opkg install --force-reinstall /tmp/office-pkg.ipk' > /tmp/office-cut.sh"
   else hot_helper "$1" /tmp/oc-hot.sh && vm "echo 'exec sh /tmp/oc-hot.sh /tmp/office-pkg.ipk' > /tmp/office-cut.sh"; fi || return
   on_router 90 "db() { echo \"\$(grep -c '^Package: ' /usr/lib/opkg/status) packages, last line '\$(tail -n 1 /usr/lib/opkg/status)'\"; }; whole=\$(db)
      f=/$PKG_FILE; was=\$(ls -i \$f | awk '{ print \$1 }') && record=\$($PKG_RECORD) && ln \$f /root/office-was && sync || exit 1
      setsid sh /tmp/office-cut.sh > /tmp/office-hot.out 2>&1 < /dev/null &
      # without a pause, because the router's sleep takes whole seconds only, and with built-in commands
      # only: on a busy host opkg is done before a loop that starts processes sees it
      read -r now x < /proc/uptime; end=\$((\${now%%.*} + 60))
      while [ \$f -ef /root/office-was ]; do read -r now x < /proc/uptime; [ \${now%%.*} -lt \$end ] || { echo 'opkg did not begin to replace the files in 60 s'; rm /root/office-was; cat /tmp/office-hot.out; exit 1; }; done
      killall -STOP opkg || { echo 'opkg does not run any more'; exit 1; }
      rm /root/office-was
      # opkg writes its database anew in place meanwhile. Cut short there it takes no package any more, ours
      # or not (../first-run.md); here it goes on in short steps until the database is whole
      i=0; while [ \"\$(db)\" != \"\$whole\" ]; do
         i=\$((i + 1)); [ \$i -le 500 ] || { echo \"the database of opkg stays cut short: \$(db), was \$whole\"; killall -CONT opkg; exit 1; }
         killall -CONT opkg; killall -STOP opkg || { echo 'opkg does not run any more'; exit 1; }
      done
      now=\$($PKG_RECORD)
      case \"\$now\" in \"\$record\") ;; *' installed '*) echo \"opkg had finished: \$record -> \$now\"; killall -CONT opkg; exit 1 ;; esac
      echo \"opkg (pid \$(pidof opkg)) stopped while it replaces the files: \$f was inode \$was, is \$(ls -i \$f 2>/dev/null || echo gone); opkg had \$record, has \${now:-no record}; \$(db), after \$i steps\""
}
# install_killed <ipk> [opkg]: kill the install there. Proves "install-cut"
install_killed() {
   local e; e=$(install_stopped "$@") || { echo "$e"; return 1; }
   # not its guard (TXE-13744), a process of its own, whose part begins when the install is killed
   local helper="^sh /tmp/oc-hot.sh /tmp/office-pkg.ipk"; [ "${2:-}" = opkg ] && helper=""
   # the helper first: it would go on when opkg ends. Each kill needs a process, and each is checked
   on_router 30 "h=''; [ -z '$helper' ] || { h=\$(pgrep -f '$helper') && [ -n \"\$h\" ] && kill -9 \$h || { echo 'no $helper to kill'; exit 1; }; }
      o=\$(pidof opkg) && [ -n \"\$o\" ] && kill -9 \$o || { echo 'no opkg to kill'; exit 1; }
      sleep 1
      for p in \$h \$o; do case \"\$(sed 's/^[^)]*) //' /proc/\$p/stat 2>/dev/null)\" in ''|Z*) ;; *) echo \"\$p still runs\"; exit 1 ;; esac; done" &&
   proven install-cut "$e; killed"
}
# install_power_cut <ipk>: cut the router's power there, and start it again. Proves "install-cut",
# "rebooted"
install_power_cut() {
   local e was pid from; was=$(boot_id) && [ -n "$was" ] && pid=$(cat "$IMG.pid") || return 1
   e=$(install_stopped "$1") || { echo "$e"; return 1; }
   from=$(mono)
   kill -9 "$pid" || return 1
   sleep 1; ! kill -0 "$pid" 2>/dev/null || { echo "the VM still runs"; return 1; }
   proven install-cut "$e; power cut"; rm -f "$IMG.pid"
   boot "$IMG" && router_back "$was" "$from"
}

# --- changes that an operation is meant to make
# allow_replaced "<service/instance>" "<reason>": its process was replaced by another that runs
allow_replaced() {
   allow "process $1: pid <n> started <n> -> pid <n> started <n>" "$2"
   local n; for n in 1 2 4; do allow "process $1 workers: $n -> $n, $n of them new" "$2"; done
}
# allow_fw4_made "<reason>": the rule set of firewall4 was made anew, which takes OpenClash's rules away for some
# seconds. Nothing of ours may do that (compare.py, firewall)
allow_fw4_made() { allow "firewall rules of firewall4: made at handle <n> -> made at handle <n>" "$1"; }
# the package's own version and code, which an install, upgrade or rollback is meant to change. A
# file under /etc/openclash that existed is the user's: it may not change
allow_package_files() {
   allow "package luci-app-openclash" "the package itself"
   allow "file /etc/init.d/openclash" "the package's code"
   allow "file /etc/openclash/*: new: *" "a file the package brings"
}
# instance 2's own, by what happens to it: "new" when it is added, "gone" when it is removed. Instance
# 1 leaves its range alone meanwhile (docs/multi-instance.md)
instance2_allow() {
   local p what="new: *" rule=added guard=now end="" why="instance 2's own"
   [ "${1:-new}" = gone ] && { what="gone (was: *"; rule=removed; guard="no longer"; end=")"; }
   for p in "config openclash_2.*" "config openclash_2" "config firewall.openclash_2*" "file /etc/openclash_2/*" "file /etc/init.d/openclash_2" "file /etc/rc.d/*openclash_2" \
      "process openclash_2/*" "process openclash_2-watchdog/*" "nft inet fw4 * oc2_*" "nft inet fw4 set openclash_excl*" "clash openclash_2 *" "listener *:7974" "listener *:7990" \
      "listener *:7991" "listener *:7992" "listener *:7993" "listener *:7995" "listener *:9190" "route IPv4 table 355 *"; do
      allow "$p: $what" "$why"
   done
   allow "nft inet fw4 chain *: $rule: *oc2*" "$why"
   allow "policy-rule IPv4 priority <n>: ${what%\*}{\"fwmark\": \"0x163\", \"src\": \"all\", \"table\": \"355\"}$end" "$why"
   why="instance 1 leaves instance 2's range alone (docs/multi-instance.md)"
   allow "nft inet fw4 chain *: $guard leaves out the other instances' sources: *" "$why"
   allow "nft inet fw4 chain *: $rule: ip* saddr @openclash_excl* counter return comment \"OpenClash Instance Exclusion\"" "$why"
}
# instance 2 was restarted, by procd or by us: another core, and all else of it as it was
instance2_restart_allow() { allow_replaced "openclash_2/*" "$1"; allow_replaced "openclash_2-watchdog/*" "$1"; }
# all that is instance 1's own, for operations that remove OpenClash. What its clients lose by that
# is not allowed here, and is reported
allow_openclash_gone() {
   local p why="OpenClash's own"
   for p in "package luci-app-openclash" "config openclash*" "config firewall.openclash*" "config ucitrack.@openclash*" "file /etc/init.d/openclash" \
      "file /etc/rc.d/*openclash" "file /etc/openclash/*" "process openclash/*" "process openclash-watchdog/*" "clash openclash *" "nft inet fw4 chain openclash*" "nft inet fw4 set china_ip_route*" \
      "nft inet fw4 set lan_ac_*" "nft inet fw4 set localnetwork" "policy-rule IPv4 priority 999" "route IPv4 table 354 *" \
      "listener *:7874" "listener *:7890" "listener *:7891" "listener *:7892" "listener *:7893" "listener *:7895" "listener *:9090"; do
      allow "$p: gone (was: *" "$why"
   done
   allow "nft inet fw4 chain *: removed: *penclash*" "$why"
   allow "nft inet fw4 chain *: removed: *OpenClash*" "$why"
}

# --- what the released v0.48.002_p1 is known to do; an entry goes when a fix is in the package under test
REPLACED="pid <n> started <n> -> pid <n> started <n>"
known_web_restart() { # [<times nginx> <times uhttpd> <last second it happens>]: open connections to them are closed
   local why="TXE-13741 a package install restarts uhttpd and nginx's workers"
   known "process uhttpd/instance1: $REPLACED" "$why"
   known "process nginx/instance1 workers: 2 -> 2, 2 of them new" "$why"
   known_closed nginx "${1:-1}" "${3:-8}" "$why"; known_closed uhttpd "${2:-1}" "${3:-8}" "$why"
}
known_closed() { # <service> <times> <last second> <why>. Closings more than 10 s apart are a line each
   if [ "$3" -le 20 ]; then known "broken http to $1: $2x from <0-$3> s to <0-$3> s: closed by the other side" "$4"
   else known "broken http to $1: 1x from <0-$3> s to <0-$3> s: closed by the other side" "$4" "$2"; fi
}
known_nginx_files() {
   known "file /etc/nginx/conf.d/openclash.*: new: *" "TXE-13741 an install, of stock too, adds the dashboard to nginx (the office image got nginx after OpenClash)" 2
}
# <why>: instance 1 was stopped, or instance 2 in an office whose dnsmasq serves only local names
known_dnsmasq_restart() {
   local why="${1:-TXE-13741 stopping instance 1 restarts dnsmasq, with stock too}"
   known "process dnsmasq/cfg01411c: $REPLACED" "$why"
   known "process dnsmasq/cfg01411c workers: 1 -> 1, 1 of them new" "$why"
   known "gap a device that joins: <3-14> s without an answer, from <0-400> s" "$why" 0-4
}
# hot_rollback: stock, with the helper of our package. Proves "installed"
hot_rollback() {
   hot_helper "$PACKAGE" /tmp/oc-hot.sh && put_package "$STOCK" /tmp/office-pkg.ipk &&
   install_with "$STOCK" on_router 300 "sh /tmp/oc-hot.sh /tmp/office-pkg.ipk"
}
# known_all "<ticket> <reason>": a known failure from each line of stdin, "[<count>x ]<pattern>"
known_all() {
   local l
   while read -r l; do
      if [[ "$l" =~ ^([0-9]+)x\ (.*)$ ]]; then known "${BASH_REMATCH[2]}" "$1" "${BASH_REMATCH[1]}"; else known "$l" "$1"; fi
   done
}
# instance 1's core was stopped and started again: its clients lose Clash for so long, and all comes back.
known_instance2_stop() { # the office's dnsmasq answers only local names
   known_dnsmasq_restart "TXE-13739 stopping instance 2 restarts a dnsmasq that does not resolve www.apple.com"
}
# known_past_clash <times> <latest second it begins> <least s> <most s>: meanwhile whoever asks by address
# leaves directly, past Clash: with stock OpenClash too, and seen only since a probe asks for the exit
known_past_clash() {
   local w="TXE-13765 while Clash is away its clients leave directly, with stock too" p span b="from <0-$2> s"
   span="$b to <$3-$(($2 + $4 + ($1 - 1) * 70))> s"
   for p in "new connections" "new udp"; do
      known "past $p by address through Clash: exit=203.0.113.193, $span" "$w" "$1-$((2 * $1))"
      # until the rules are gone, and when they come before the core listens
      known "gap $p by address through Clash: <0.5-4> s without an answer, from <0-$(($2 + $4 + ($1 - 1) * 70))> s" "$w" "0-$((2 * $1))"
   done
   for p in "[Errno 111] Connection refused" "closed by the other side" "timed out"; do
      known "broken new connections by address through Clash: <1-60>x $span: $p" "$w" "0-$((2 * $1))"
   done
   known_offloaded "$2" "$4" "$1"
}
# known_offloaded <latest second it begins> <most s> [<times>]: an open UDP flow that leaves while the rules are
# away is offloaded (software flow offloading is on, as in the office). It then skips the rules when they are
# back, for as long as it does not pause: with no answer, or from the direct exit. Without offloading 0 of 6
known_offloaded() {
   local w="TXE-13765 an open UDP flow stays past Clash, because it was offloaded meanwhile" e=$(($1 + $2 + (${3:-1} - 1) * 70))
   sometimes "lost udp through Clash: no answer from <0-$e> s until the end, <20-300> s later" "$w"
   known "past udp through Clash: exit=203.0.113.193, from <0-$e> s to <1-400> s" "$w" "0-${3:-1}"
   # where the rules go away more than once, it can come back with a later time
   [ "${3:-1}" = 1 ] || known "gap udp through Clash: <20-$((${3:-1} * 70))> s without an answer, from <0-$e> s" "$w" "0-${3:-1}"
   # the rules of instance 2 come after those of instance 1, so it is away for longer
   [ -z "${INSTANCE2:-}" ] || {
      sometimes "lost udp of the annex: no answer from <0-$((e + 20))> s until the end, <20-300> s later" "$w"
      known "past udp of the annex: exit=203.0.113.193, from <0-$((e + 20))> s to <1-400> s" "$w" "0-${3:-1}"
   }
}
# known_clash_away "<ticket> <reason>" <least seconds> <most seconds>
known_clash_away() {
   # what known_after_start allows can follow within 10 s, and is then the same line
   local p r="<0-5>" e="<$2-$(($3 + 35))>" unreachable="[Errno 101] Network is unreachable"
   known_all "$1" <<E2
process openclash/openclash: $REPLACED
process openclash-watchdog/openclash-watchdog: $REPLACED
dns laptop whoami.test A: NOERROR A 198.18.<n> -> NOERROR A 198.18.<n>
dns laptop whoami.test A over TCP: NOERROR A 198.18.<n> -> NOERROR A 198.18.<n>
dns printer whoami.test A: NOERROR A 198.18.<n> -> NOERROR A 198.18.<n>
dns answers to the probe dns through AdGuard Home, mosdns and Clash: rcode 2, from $r s
dns answers to the probe dns through AdGuard Home, mosdns and Clash: rcode 0 198.18.<0-1>, from <5-$3> s
gap new connections through Clash: <$2-$3> s without an answer, from $r s
broken new connections through Clash: <50-300>x from $r s to $e s: $unreachable
E2
   for p in "tcp through Clash" "tcp of the static lease through Clash"; do known_all "$1" <<E2
gap $p: <$2-$3> s without an answer, from $r s
broken $p: 1x from $r s to $r s: closed by the other side
broken $p: <50-300>x from $r s to $e s: $unreachable
E2
   done
   # or it does not come back at all (known_offloaded)
   sometimes "gap udp through Clash: <$2-$3> s without an answer, from $r s" "$1"
   known_past_clash 1 5 "$2" "$3"
   known_after_start "$3"
}
# known_after_start <second>: for about two minutes after instance 1's core started again, now and then new
# connections fail for a moment, with stock too
known_after_start() {
   local why="TXE-13741 after Clash started again some new connections fail for a moment, with stock too"
   known "gap new connections through Clash: <0.5-3.5> s without an answer, from <$1-140> s" "$why" 0-5
   known "broken new connections through Clash: <1-200>x from <$1-140> s to <$1-140> s: [Errno 101] Network is unreachable" "$why" 0-5
}
# at boot instance 2's script acts as instance 1: nothing of instance 2 runs, and instance 1 is under
# its service, without an exclusion set
known_instance2_boot() {
   # in some boots two starts of OpenClash run at the same moment, and each writes the rules
   local l why; while read -r l; do sometimes "$l" "TXE-13739 two starts at the same moment at boot write the rules twice"; done <<'E2'
nft inet fw4 chain input: added: meta mark 0x00000162 accept comment "OpenClash TPROXY Accept"
nft inet fw4 chain input: added: ct status dnat accept comment "OpenClash Redirect Accept"
nft inet fw4 chain openclash: added: ct direction reply counter return
nft inet fw4 chain openclash: added: ip protocol tcp counter redirect to :7892
nft inet fw4 chain openclash: added: ip protocol tcp ip daddr 198.18.0.0/16 counter redirect to :7892
nft inet fw4 chain openclash: added: ip saddr @lan_ac_black_ips counter return
nft inet fw4 chain openclash_mangle: added: ct direction reply counter return
nft inet fw4 chain openclash_mangle: added: ip daddr @localnetwork counter return
nft inet fw4 chain openclash_mangle: added: ip protocol udp counter jump openclash_upnp
nft inet fw4 chain openclash_mangle: added: ip saddr @lan_ac_black_ips counter return
nft inet fw4 chain openclash_mangle: added: meta l4proto udp ip daddr 198.18.0.0/16 meta mark set 0x00000162 tproxy ip to 127.0.0.1:7895 counter accept
nft inet fw4 chain openclash_mangle: added: meta l4proto udp meta mark set 0x00000162 tproxy ip to 127.0.0.1:7895 counter accept
nft inet fw4 chain openclash_mangle_output: added: ct direction reply counter return
nft inet fw4 chain openclash_mangle_output: added: ip daddr @localnetwork counter return
nft inet fw4 chain openclash_mangle_output: added: meta l4proto udp ip daddr 198.18.0.0/16 meta mark set 0x00000162 counter accept
nft inet fw4 chain openclash_mangle_output: added: meta mark set 0x00000162 counter accept
nft inet fw4 chain openclash_output: added: ct direction reply counter return
nft inet fw4 chain openclash_output: added: ip daddr @localnetwork counter return
nft inet fw4 chain openclash_output: added: ip protocol tcp counter redirect to :7892
nft inet fw4 chain openclash_output: added: ip protocol tcp ip daddr 198.18.0.0/16 counter redirect to :7892
nft inet fw4 chain openclash_output: added: meta skgid 65534 counter return
nft inet fw4 chain openclash_wan_input: added: th dport { 7874, 7890, 7891, 7892, 7893, 7895, 9090 } counter reject
E2
   known_all "TXE-13739 at boot instance 2's script acts as instance 1" <<'E2'
clash openclash_2 API: new: no-answer
40x clash openclash_2 *: gone (was: *
12x listener *: gone (was: clash)
6x nft inet fw4 chain oc2_openclash*: gone (was: *
5x nft inet fw4 set oc2_*: gone (was: *
12x nft inet fw4 chain *: removed: *oc2*
9x nft inet fw4 chain *: added: *penclash*
nft inet fw4 chain output: added: ip protocol icmp icmp type echo-request ip daddr 198.18.0.0/16 counter reject with icmp port-unreachable comment "OpenClash ICMP OUTPUT REJECT"
nft inet fw4 set openclash_excl: removed: element 203.0.113.96/27
policy-rule IPv4 priority 998: removed: {"fwmark": "0x163", "src": "all", "table": "355"}
policy-rule IPv4 priority 998: added: {"fwmark": "0x162", "src": "all", "table": "354"}
8x route IPv4 table 355 *: gone (was: *
process openclash/openclash: gone (was: pid <n> started <n>)
process openclash-watchdog/openclash-watchdog: pid <n> started <n> -> not running
process openclash_2-watchdog/openclash_2-watchdog: gone (was: pid <n> started <n>)
E2
   why="TXE-13739 two starts write firewall.openclash at the same moment: fw4 then refuses the whole config at the next boot"
   sometimes "config firewall.openclash.path: gone (was: '/var/etc/openclash.include')" "$why"
   sometimes "config firewall.openclash.type: gone (was: 'script')" "$why"
}
