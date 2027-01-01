#!/bin/bash
# offload: no connection of an engineer takes the kernel's fast path, which our table does not see
. /lab/lib.sh
cores_up 60; install; r "$P open 1; $P open 2"; clients
r 'ip link add link br-lan name dmz0 type vlan id 901; ip addr add 172.31.0.1/24 dev dmz0; ip link set dmz0 up
   uci set firewall.@defaults[0].forward=ACCEPT; uci set firewall.@defaults[0].flow_offloading=1; fw4 -q reload; uci revert firewall'
tagged dm 901 172.31.0.5/24 172.31.0.1
ns ocA python3 /lab/ticker.py 10.0.0.100 8090 & ns dm python3 /lab/ticker.py 172.31.0.5 8090 & sleep 1
ip -n ocA route add 172.31.0.0/24 via 10.0.0.1
r "$P ensure 1; $P office 10.0.0.100 tcp 8088 10.0.0.100 tcp 8090 10.0.0.100 udp 8090"
r 'nft list chain inet fw4 forward | grep -n "flow add\|oc-office\|Handle forwarded"'
fast() { r "grep OFFLOAD /proc/net/nf_conntrack | grep -c 'src=$1'"; }
round() { # round <label>
   ns e1 python3 /lab/ticker.py client 10.0.0.100 8090 12 > /tmp/t.e1 & local e=$!; ns ocA python3 /lab/ticker.py client 172.31.0.5 8090 9 > /tmp/t.lan & for _ in 1 2 3 4; do sleep 1; [ "$(fast 10.0.0.100)" = 0 ] || break; done
   want "$1: a connection of someone else takes the fast path" '^[1-9]' "$(fast 10.0.0.100)"
   want "$1: none of an engineer's does" '^0$' "$(fast 10.40.1.)"
   # the gate closes and the daemon dies before it has ended what is open
   r 'nft delete element inet oc_office open { oceng1 }'; C=$(date +%s); wait $e
   L=$(sed 's/.*last=\([0-9]*\).*/\1/' /tmp/t.e1); [ "$L" -le $((C + 1)) ] && ok "$1: closing alone stops it: $(cat /tmp/t.e1)" || bad "$1: it went on for $((L - C)) s after closing: $(cat /tmp/t.e1)"
   r "$P block 1; $P open 1" 2>/dev/null
}
r 'nft list flowtables | grep -q devices || echo no flowtable'
round "flow_offloading of fw4"
r 'uci set firewall.@defaults[0].forward=ACCEPT; fw4 -q reload; uci revert firewall
   D=$(ls /sys/class/net/br-lan/brif | tr "\n" "," | sed "s/,$//")
   nft "add table inet other; add flowtable inet other ft { hook ingress priority 0; devices = { $D }; }; add chain inet other forward { type filter hook forward priority -200; }; add rule inet other forward meta l4proto { tcp, udp } flow add @ft"; nft list table inet other'
round "a rule of someone else, before ours"
echo "== UDP through the core, whose destination becomes an office service"
ip -n ocA addr add 192.0.2.60/32 dev lo; r 'ip route add 192.0.2.60/32 via 10.0.0.100'; ns ocA python3 /lab/reach.py echo 192.0.2.60 8091 & sleep 1
S="10.0.0.100 tcp 8088 10.0.0.100 tcp 8090 10.0.0.100 udp 8090"
ns e1 python3 /lab/reach.py keep 192.0.2.60 8091 14 > /tmp/k.e1 & K=$!; ns e2 python3 /lab/ticker.py client 10.0.0.100 8090 14 > /tmp/t.e2 & K2=$!; sleep 3
want "it goes to the core" '^[1-9]' "$(r "grep -c 'src=10.40.1.50 dst=192.0.2.60.*dport=8091' /proc/net/nf_conntrack")"
r "$P office $S 192.0.2.60 udp 8091"; sleep 4
want "now it is an office connection" '^[1-9]' "$(r "grep 'src=10.40.1.50 dst=192.0.2.60.*dport=8091' /proc/net/nf_conntrack | grep -vc UNREPLIED")"
want "and does not take the fast path" '^0$' "$(fast 10.40.1.)"
r 'nft delete element inet oc_office open { oceng1 }'; C=$(date +%s); wait $K $K2
L=$(sed 's/.*last=\([0-9]*\).*/\1/' /tmp/k.e1); [ "$L" -gt 0 ] && [ "$L" -le $((C + 1)) ] && ok "closing alone stops it: $(cat /tmp/k.e1)" || bad "it went on for $((L - C)) s after closing: $(cat /tmp/k.e1)"
want "an office connection of engineer 2 stayed" 'end=open' "$(cat /tmp/t.e2)"
r "$P open 1"; r "$P inspect 1"; echo "DONE fails=$FAILS"
