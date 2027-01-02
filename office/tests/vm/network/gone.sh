#!/bin/bash
# gone: while connections are open the engineers' interfaces go down and then away, the policy rules too, as at a
# restart of the network. What is still on its way to an engineer leaves by no other interface
. /lab/lib.sh
cores_up 60; put; r "$P ensure 1 && $P ensure 2 && $P office 10.0.0.100 tcp 8088 10.0.0.100 tcp 8090; $P open 1; $P open 2"; clients
ns ocA python3 /lab/ticker.py 10.0.0.100 8090 & sleep 1
left() { OUT=$(python3 /lab/wan.py /work/wan.pcap "$T"); echo "$OUT" | awk -v to="$1" '/^LEAK/ && index($4, to) == 1 { n += $2 } END { print n + 0 }'; } # left <address:>: packets to it on the WAN port
dropped() { r "nft list chain inet oc_office $1" | sed -n 's/.*counter packets \([0-9]*\) .*"to an engineer by another way".*/\1/p'; }
more() { echo $(($(dropped "$1") - ${2:-0})); } # more <chain> <before>
round() { # round <label> <command> <which packets to an engineer there still are>
   local out fwd e; echo "== $1"; start_load e1 # a stream through the core, and everything else a device can send
   ns e2 python3 /lab/ticker.py client 10.0.0.100 8090 26 > /tmp/t.e2 & e=$!; sleep 1
   out=$(dropped output); fwd=$(dropped forward); T=$(date +%s.%N)
   r "$2; echo \$(ip link show up type vlan | grep -c oceng) \$(ip link show type vlan | grep -c oceng) \$(ip rule | grep -cE '^40[1-6]:') interfaces up, interfaces, policy rules"
   sleep 4; want "$1: answers of a core that left by the WAN" '^0$' "$(left 10.40.1.50:)"
   want "$1: answers of an office service that did" '^0$' "$(left 10.40.2.50:)"; want "$1: the table dropped those" '^[1-9]' "$(more forward "$fwd")"
   # without its interface a core has no address to answer from, so there is nothing of it to drop
   [ "$3" = core ] && want "$1: and those of the core" '^[1-9]' "$(more output "$out")"
   out=$(dropped output); r 'ping -c 2 -W 1 10.40.1.60' >/dev/null 2>&1; sleep 1
   want "$1: packets of the router itself that did" '^0$' "$(left 10.40.1.60:)"; want "$1: the table dropped those" '^[1-9]' "$(more output "$out")"
   want "$1: the check notices" 'complete: false' "$(r "$P inspect 1" 2>/dev/null)"
   cores_up 5 && ok "$1: loopback works: the cores answer" || bad "$1: the cores do not answer on loopback"
   r "$P ensure 1 && $P ensure 2"; want "$1: made again" 'complete: true' "$(r "$P inspect 1" 2>/dev/null)"
   want "$1: the router reaches the gateway address" ' 0% packet loss' "$(r 'ping -c 1 -W 1 10.40.1.1' | grep loss)"
   want "$1: e1 has their own exit" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
   want "$1: e2 reaches the office service" '^open' "$(ns e2 $E try tcp 10.0.0.100 8088)"
   wait $e; stop_load e1; want "$1: the connection through the core goes on" 'end=open' "$(cat /tmp/stream.e1)"
   want "$1: the one to the office too" "end=open" "$(cat /tmp/t.e2)"
   wan "$1: from beginning to end" "$T"
}
round "interfaces down" 'ip link set oceng1 down; ip link set oceng2 down' core
round "interfaces and policy rules gone" 'ip link del oceng1; ip link del oceng2; for p in 401 402 403 404 405 406; do while ip rule del pref $p 2>/dev/null; do :; done; done' router
inst1 end; echo "DONE fails=$FAILS"
