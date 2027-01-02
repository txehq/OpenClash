# engineers.sh: for the operations beside engineers (TXE-13765), beside ../inside/lib.sh. Such an operation
# says ENGINEERS=<n>: one.sh then gives the office n engineers' devices, asks as they do before, during and after the
# operation, and has every frame of the WAN port written and read (../inside/leaks.py).
#
# The networks are the real ones: /state/netctl is the network part of openclash-office without the daemon
# (go build -o "$OCVM_DIR/netctl" ./tests/vm/netctl in office/). The cores are instances 11 and up of
# luci-app-openclash, made by hand until the daemon makes them (TXE-13759).

# the worst profile an engineer can have: it sends everything internal out directly, so that only the router keeps the core away
engineer_profile() { # <slot>
   cat <<E2
proxies:
  - {name: exit, type: socks5, server: 203.0.113.194, port: $((10910 + $1)), udp: true}
proxy-groups:
  - {name: PROXY, type: select, proxies: [exit]}
rules:
  - IP-CIDR,192.0.2.0/24,DIRECT,no-resolve
  - IP-CIDR,198.51.100.0/24,DIRECT,no-resolve
  - IP-CIDR,203.0.113.0/25,DIRECT,no-resolve
  - IP-CIDR,203.0.113.128/27,DIRECT,no-resolve
  - IP-CIDR,203.0.113.224/28,DIRECT,no-resolve
  - IP-CIDR,10.0.0.0/8,DIRECT,no-resolve
  - MATCH,PROXY
E2
}
# put_netctl [<directory on the router>]: where it survives a reboot unless said otherwise
NETCTL=/root/netctl
put_netctl() {
   [ -f /state/netctl ] || { echo "no netctl in the state directory (see router/engineers.sh)"; return 1; }
   vm "cat > $NETCTL && chmod 755 $NETCTL" < /state/netctl
}
# engineers_cores <first> <last>: their instances, as the daemon sets them: no rules of their own in firewall4
engineers_cores() {
   local s n
   vm "[ -f /etc/config/openclash_instances ] || touch /etc/config/openclash_instances
      uci set openclash_instances.settings=instances; uci set openclash_instances.settings.limit=41; uci commit openclash_instances" || return 1
   for s in $(seq "$1" "$2"); do engineer_profile "$s" | vm "cat > /tmp/eng-$s.yaml" || return 1; done
   on_router $((60 + 20 * ($2 - $1 + 1))) "for s in \$(seq $1 $2); do
      n=\$((10 + s)); c=openclash_\$n
      sh /usr/share/openclash/openclash_instance.sh add \$n >/dev/null || exit 1
      mkdir -p /etc/\$c/config && mv /tmp/eng-\$s.yaml /etc/\$c/config/e.yaml
      uci set \$c.config.config_path=/etc/\$c/config/e.yaml
      printf '#!/bin/sh\nsed -i /^routing-mark:/d \"\$1\"; echo \"routing-mark: %s\" >> \"\$1\"\n' \$((0x14000 + s)) > /etc/\$c/custom/openclash_custom_overwrite.sh
      uci add_list \$c.config.instance_src_cidr=10.40.\$s.0/24
      uci set \$c.config.enable_redirect_dns=0; uci set \$c.config.china_ip_route=0
      uci set \$c.config.external_firewall=1; uci set \$c.config.enable=1; uci commit \$c; /etc/init.d/\$c enable
   done
   for s in \$(seq $1 $2); do /etc/init.d/openclash_\$((10 + s)) start >/dev/null 2>&1 & done; wait" || return 1
   # the mark by which the router knows what a core sends. Without it none of the rules about a core applies
   for s in $(seq "$1" "$2"); do vm "grep -qx 'routing-mark: $((0x14000 + s))' /etc/openclash_$((10 + s))/*.yaml" || { echo "the core of engineer $s has no mark"; return 1; }; done
   for s in $(seq "$1" "$2"); do n=$((10 + s)); core_ready "$n" && core_answers "$n" || return 1; done
}
# engineers_nets <first> <last>: their networks, made and opened, and a lease for each device
engineers_nets() {
   local s
   on_router $((30 + 5 * ($2 - $1 + 1))) "for s in \$(seq $1 $2); do $NETCTL ensure \$s && $NETCTL open \$s || exit 1; done" || return 1
   for s in $(seq "$1" "$2"); do dhcp.sh "eng$s" >/dev/null || { echo "engineer $s gets no lease"; return 1; }; done
}
# engineers_gone <first> <last>: the cores and all of theirs; the networks are gone before (netctl off, or remove)
engineers_gone() {
   on_router $((60 + 15 * ($2 - $1 + 1))) "for s in \$(seq $1 $2); do
      n=\$((10 + s)); /etc/init.d/openclash_\$n stop >/dev/null 2>&1; sh /usr/share/openclash/openclash_instance.sh remove \$n || exit 1
      [ ! -e /etc/config/openclash_\$n ] && [ ! -e /etc/openclash_\$n ] || { echo \"instance \$n is left\"; exit 1; }
   done"
}
# nets_settled: as the daemon leaves it: each network made once more, now that all are known
nets_settled() { on_router $((30 + 3 * OFFICE_ENGINEERS)) "for s in \$(seq 1 $OFFICE_ENGINEERS); do $NETCTL ensure \$s || exit 1; done"; }
# engineers_ready [<seconds>]: each of them reaches their own exit
engineers_ready() {
   local s end=$((SECONDS + ${1:-60}))
   for s in $(seq 1 "$OFFICE_ENGINEERS"); do
      until ip netns exec "eng$s" curl -s -m 3 http://203.0.113.241/ | grep -qx "exit=203.0.113.$((160 + s))"; do
         [ "$SECONDS" -lt "$end" ] || { echo "engineer $s has not their own exit"; return 1; }
         sleep 1
      done
   done
}
# the connection table that the rollout asks for, and what was there before
TABLE=/etc/sysctl.d/99-office-table.conf
table_for_engineers() { vm "sysctl -n net.netfilter.nf_conntrack_max > /root/table-before; echo net.netfilter.nf_conntrack_max=262144 > $TABLE; sysctl -p $TABLE"; }
table_as_before() { vm "rm $TABLE && sysctl -w net.netfilter.nf_conntrack_max=\$(cat /root/table-before) && rm /root/table-before"; }
# engineers_up: for "prepare": our package, instance 2 with the annex where INSTANCE2=1, and all engineers at work
engineers_up() { hot_install "$PACKAGE" && { [ -z "${OFFICE_ANNEX:-}" ] || instance2_add; } && table_for_engineers && put_netctl && engineers_cores 1 "$OFFICE_ENGINEERS" && engineers_nets 1 "$OFFICE_ENGINEERS" && nets_settled && engineers_ready; }
# engineer_notices <slot> "<reason>": what an operation on this engineer may do to their own traffic while
# it lasts. What leaves past their core, or what they reach and may not, is never allowed (compare.py)
engineer_notices() {
   local p
   for p in gap broken "dns answers to the probe"; do allow "$p eng$1 *" "$2"; done
}
