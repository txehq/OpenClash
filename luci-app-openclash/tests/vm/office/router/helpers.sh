# helpers.sh: for the operations of TXE-13744 in ../ops, beside ../inside/lib.sh

# hot_refused <ipk> <reason> [<ipk whose helper it is>]: the hot install says no, and opkg's record is the
# same. Proves "refused"
hot_refused() {
   local was now out rc=0
   put_package "$1" "$ROUTER_TMP/office-pkg.ipk" && hot_helper "${3:-$1}" "$ROUTER_TMP/oc-hot.sh" && was=$(vm "$PKG_RECORD") || return 1
   out=$(on_router 120 "sh $ROUTER_TMP/oc-hot.sh $ROUTER_TMP/office-pkg.ipk") || rc=$?
   echo "$out"; now=$(vm "$PKG_RECORD") || return 125
   [ "$rc" = 1 ] && [ -n "$was" ] && [ "$was" = "$now" ] && grep -q "^hot install: refused, nothing was changed: $2" <<< "$out" || { echo "not refused: rc=$rc, \"$was\" -> \"$now\""; return 1; }
   proven refused "rc=1, $(grep refused <<< "$out"); opkg has $now"
}
# healed <ipk>: nobody does anything after a kill: within a minute the version of this package is back,
# whole, and nothing is left of the install. Proves "healed"
healed() {
   prove healed on_router 90 "i=0; while [ -e /etc/openclash.keep ] && [ \$i -lt 60 ]; do sleep 1; i=\$((i + 1)); done
      ls -d /etc/openclash.keep* /etc/uci-defaults/*openclash* 2>/dev/null && { echo 'left over'; exit 1; }
      for f in \$(grep -v '^/etc/uci-defaults/\|^/usr/share/openclash/ui/' /usr/lib/opkg/info/luci-app-openclash.list); do [ -e \$f ] || { echo \"missing: \$f\"; exit 1; }; done
      [ \"\$(sha256sum /$PKG_FILE | cut -d' ' -f1)\" = $(ipk_sha "$1" "$PKG_FILE") ] || { echo 'files of another version'; exit 1; }
      [ \"\$(opkg status luci-app-openclash | sed -n 's/^Version: //p')\" = $(ipk_field "$1" Version) ] || { echo 'opkg has another version'; exit 1; }
      echo \"after \$i s version $(ipk_field "$1" Version) is back, whole\""
}
# evidence: what an operation's script on the router has found and written there
evidence() { vm "cat $ROUTER_TMP/office-evidence"; }

# servfail_known: for operations that install dozens of times. Under disk load AdGuard Home now and then
# gets no answer from mosdns for 5 s and says SERVFAIL. Measured on 2027-01-01, a query every 50 ms: 2 of
# 6001 while the router only unpacked and copied files, without opkg or OpenClash, 4 of 3000 during 39
# installs, 0 of 6001 idle; Clash itself answered all of them, within 22 ms
servfail_known() { known "dns answers to the probe dns through AdGuard Home, mosdns and Clash: rcode 2, from <0-900> s" "TXE-13744 disk load alone makes AdGuard Home say SERVFAIL now and then (router/helpers.sh)" 0-12; }

# next_payload <ipk> <out>: next_version, with one script that differs, so that files of one version beside
# those of the other are noticed
next_payload() {
   local t f=usr/share/openclash/openclash_geo.sh; t=$(mktemp -d)
   next_version "$1" "$t/v.ipk" && mkdir "$t/p" "$t/d" && tar -xzf "$t/v.ipk" -C "$t/p" && tar -xzpf "$t/p/data.tar.gz" -C "$t/d" &&
   echo "# payload p99" >> "$t/d/$f" &&
   { [ ! -f "$t/d/usr/share/openclash/files.md5" ] || sed -i "s#^.*  \./$f\$#$(md5sum < "$t/d/$f" | cut -d' ' -f1)  ./$f#" "$t/d/usr/share/openclash/files.md5"; } &&
   tar --owner=0 --group=0 -czf "$t/p/data.tar.gz" -C "$t/d" . && tar -czf "$2" -C "$t/p" . && rm -rf "$t"
}

# half_setup: for "prepare": two instances, and v0.48.002_p1 was replaced by the next version, but only half
# of the settings are back, with all of them in openclash.legacy: a power cut at the end of plain opkg
half_setup() {
   hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk &&
      put_package /work/next.ipk /tmp/next.ipk && hot_helper /work/next.ipk /tmp/oc-next.sh &&
      vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh" &&
      on_router 200 'sh /tmp/office-sums.sh settings > /tmp/was
         opkg install /tmp/next.ipk > /tmp/o 2>&1 &
         while [ ! -f /etc/openclash.legacy/complete ]; do kill -0 $! 2>/dev/null || { cat /tmp/o; exit 1; }; done
         cp -al /etc/openclash.legacy /root/legacy; wait $!; [ ! -e /etc/openclash.legacy ]' &&
      core_ready 1 && core_ready 2
}
# half_now: and on the router
half_now() {
   on_router 60 'mkdir -p /etc/openclash.legacy; cp -a /root/legacy/. /etc/openclash.legacy; touch /etc/openclash.legacy/complete
      echo "half" > /etc/openclash/custom/openclash_custom_rules.list; rm /etc/openclash/config/office.yaml /etc/config/openclash_2
      sh /tmp/office-sums.sh settings | cmp -s - /tmp/was && { echo "nothing is missing"; exit 1; }; true'
}

# note_package <version> <out> [<postinst command>]: a small package with one settings file, /etc/office_note
note_package() {
   local t; t=$(mktemp -d)
   mkdir -p "$t/c" "$t/d/etc" && echo "version $1" > "$t/d/etc/office_note" && echo /etc/office_note > "$t/c/conffiles" && echo 2.0 > "$t/debian-binary" &&
   { [ -z "${3:-}" ] || { printf '#!/bin/sh\n%s\n' "$3" > "$t/c/postinst" && chmod 755 "$t/c/postinst"; }; } &&
   printf 'Package: office-note\nVersion: %s\nArchitecture: all\nInstalled-Size: 1\nDescription: for a test\n' "$1" > "$t/c/control" &&
   tar --owner=0 --group=0 -czf "$t/control.tar.gz" -C "$t/c" . && tar --owner=0 --group=0 -czf "$t/data.tar.gz" -C "$t/d" . &&
   tar --owner=0 --group=0 -czf "$2" -C "$t" ./debian-binary ./control.tar.gz ./data.tar.gz && rm -rf "$t"
}

# known_away <times> <latest second it begins> <least s> <most s>: instance 1's clients without Clash
known_away() {
   # after the second time the single failures of known_after_start may follow without a pause
   local w="TXE-13741 plain opkg stops the core, and it starts again" b="from <0-$2> s" e="<1-$(($2 + $4 + 35 + ($1 - 1) * 70))>" d="dns answers to the probe dns through AdGuard Home, mosdns and Clash" p
   known "$d: rcode 2, $b" "$w" "1-$(($1 + 1))"   # once more under load, as servfail_known
   known "$d: rcode 0 198.18.<0-1>, from <5-$(($2 + $4))> s" "$w" "0-$1"
   known "gap udp through Clash: <$3-$4> s without an answer, $b" "$w" "0-$1"   # or known_offloaded
   known_past_clash "$1" "$2" "$3" "$4"
   for p in "new connections" tcp "tcp of the static lease"; do
      known "gap $p through Clash: <$3-$4> s without an answer, $b" "$w" "$1"
      # two times close together are one line
      known "broken $p through Clash: <20-700>x $b to $e s: [Errno 101] Network is unreachable" "$w" "1-$1"
      # a connection that is there again while the core starts may be closed once more
      [ "$p" = "new connections" ] || known "broken $p through Clash: 1x $b to <0-$2> s: closed by the other side" "$w" "$1-$((2 * $1))"
      # the rules send it to the core just before that listens
      known "broken $p through Clash: <1-3>x $b to $e s: [Errno 111] Connection refused" "$w" "0-$1"
   done
}
# known_plain <one|two> [<times> <latest second>]: what plain opkg does to instance 1, and with "two" to
# instance 2 as well: it stops the cores, and they start again (docs/multi-instance.md)
known_plain() {
   local w="TXE-13741 plain opkg stops the core, and it starts again" a="NOERROR A 198.18.<n> -> NOERROR A 198.18.<n>" p
   known_dnsmasq_restart
   known_all "$w" <<E
process openclash/openclash: $REPLACED
process openclash-watchdog/openclash-watchdog: $REPLACED
E
   # now and then the new core gives the name the same address
   for p in "laptop whoami.test A" "laptop whoami.test A over TCP" "printer whoami.test A"; do sometimes "dns $p: $a" "$w"; done
   known_away "${2:-1}" "${3:-8}" 13 30
   known_after_start 25
   [ "$1" != two ] || instance2_restart_allow "plain opkg restarts the instances"
}
# known_plain_often <times> <latest second>: two instances, and plain opkg stops the cores again and again, with few
# seconds between: how often, how long and in how many pieces Clash is away is not looked at. That it is back at the
# end is, by the probes and the comparison
known_plain_often() {
   local w="TXE-13741 plain opkg stops the core, and it starts again" b="from <0-$2> s" n="0-$((4 * $1))" a="NOERROR A 198.18.<n> -> NOERROR A 198.18.<n>" p l
   known_all "$w" <<E
process openclash/openclash: $REPLACED
process openclash-watchdog/openclash-watchdog: $REPLACED
process dnsmasq/cfg01411c: $REPLACED
process dnsmasq/cfg01411c workers: 1 -> 1, 1 of them new
E
   for p in "laptop whoami.test A" "laptop whoami.test A over TCP" "printer whoami.test A"; do known "dns $p: $a" "$w" 0-1; done
   instance2_restart_allow "plain opkg restarts the instances"
   known "gap a device that joins: <3-60> s without an answer, $b" "$w" "$n"
   for p in "new connections" "new connections by address" "new udp by address" tcp "tcp of the static lease" udp; do
      known "gap $p through Clash: <0.5-120> s without an answer, $b" "$w" "$n"
      for l in "[Errno 101] Network is unreachable" "[Errno 111] Connection refused" "closed by the other side" "timed out"; do
         known "broken $p through Clash: <1-9999>x $b to <0-$2> s: $l" "$w" "$n"; done
   done
   w="TXE-13765 while Clash is away its clients leave directly, with stock too"
   for p in "new connections by address" "new udp by address" udp; do known "past $p through Clash: exit=203.0.113.193, $b to <0-$2> s" "$w" "$n"; done
   sometimes "lost udp through Clash: no answer $b until the end, <20-900> s later" "TXE-13765 an open UDP flow stays past Clash, because it was offloaded meanwhile"
   for l in "rcode 2" "rcode 0 198.18.<0-1>"; do known "dns answers to the probe dns through AdGuard Home, mosdns and Clash: $l, $b" "$w" "0-$((6 * $1))"; done
}
# When two instances start again, the one that is ready first comes first in the firewall.
# rules_moved: allows that, and rules_keep before with rules_same after the operation show that the rules
# are the same but for their order. rules_same proves "same-rules"
rules_moved() {
   local p
   for p in forward input output srcnat dstnat "mangle_*" "nat_*"; do allow "nft inet fw4 chain $p: *" "the same rules in another order"; done
   for p in 354 355; do
      allow "policy-rule IPv4 priority 99*: *\"table\": \"$p\"*" "the same rule in another place"
      allow "policy-rule IPv4 priority 99*: gone*\"table\": \"$p\"*" "the same rule in another place"
   done
}
RULES='{ nft list table inet fw4 | sed "s/counter packets [0-9]* bytes [0-9]*/counter/"; ip rule | sed "s/^[0-9]*://"; } | sort'
rules_keep() { on_router 60 "$RULES > /root/rules"; }
rules_same() {
   prove same-rules on_router 60 "$RULES > /root/rules.now
      cmp /root/rules /root/rules.now || { grep -vxFf /root/rules /root/rules.now; echo ---; grep -vxFf /root/rules.now /root/rules; exit 1; }
      echo \"the same \$(wc -l < /root/rules) firewall and policy rules\"; rm /root/rules /root/rules.now"
}
# known_old_postrm <latest second>: the postrm of stock and of v0.48.002_p1 reloads nginx
known_old_postrm() {
   local w="TXE-13744 the scripts of the version that is replaced reload nginx"
   known "process nginx/instance1 workers: 2 -> 2, 2 of them new" "$w"
   known "broken http to nginx: <1-2>x from <0-$1> s to <0-$1> s: closed by the other side" "$w"
}
