#!/bin/bash
# limits: nobody can fill the router's table of connections for the others
. /lab/lib.sh
L="python3 /lab/load.py"
cores_up 60; sleep 12
# a made-up internet behind another WAN, which can hold many connections; qemu's own cannot
ip netns add inet; ip link add vinet type veth peer name eth0 netns inet; ip link set vinet master ocbrB up
ip -n inet link set lo up; ip -n inet link set eth0 up; ip -n inet addr add 198.51.100.254/24 dev eth0
ip -n inet route add local 192.0.2.0/24 dev lo; ip -n inet addr add 192.0.2.254/32 dev lo; ip -n inet route add default via 198.51.100.1
ip -n inet route change 198.51.100.0/24 dev eth0 src 192.0.2.254 # the echo answers from there
ns inet $L serve 9200 & ns ocA $L serve 9200 &
r 'ip addr add 198.51.100.1/24 dev eth2; ip route replace default via 198.51.100.254 dev eth2
   for n in 11 12; do sed -i "1a routing-mark: $((0x14000 + n - 10))" /etc/openclash_$n/e.yaml; sed -i "s/^- IP-CIDR,192.0.2.250\/32,DIRECT/&\n- IP-CIDR,192.0.2.0\/24,DIRECT/" /etc/openclash_$n/e.yaml; done; kill -9 $(for p in $(pidof clash); do tr "\0" " " < /proc/$p/cmdline | grep -q "openclash_1[12] " && echo $p; done)'
sleep 3; cores_up 60
table() { r "cat /proc/sys/net/netfilter/nf_conntrack_count"; }
full() { r 'dmesg | grep -c "table full"'; }
size() { # size <entries>: of the table, and networks that know it
   r "echo $1 > /proc/sys/net/netfilter/nf_conntrack_max; for s in $ALL; do $P ensure \$s; $P open \$s; done" 2>/dev/null; }
probes() { rm -f /tmp/stop.p; 
   DNS=10.0.0.1:7874 ns ocA $L probe /tmp/stop.p whoami.test > /tmp/p.lan & PP="$!"; ns e2 $L probe /tmp/stop.p 192.0.2.2:9200 > /tmp/p.e2 & PP="$PP $!"; }
probed() { # probed <label> [no e2]: nothing failed
   touch /tmp/stop.p; wait $PP; want "$1: new connections of the LAN client" 'new=[0-9]{2,} failed=0 ' "$(cat /tmp/p.lan)"
   [ -n "${2:-}" ] || want "$1: new connections of engineer 2" 'new=[0-9]{2,} failed=0 ' "$(cat /tmp/p.e2)"; }
r 'touch /etc/config/oc-office; printf "config office office\n\toption portal_host portal.office.test\nconfig portal portal\n\toption enabled 1\n" > /etc/config/oc-office'
ALL="1 2"; put; clients; r "$P office 10.0.0.100 tcp 8088"; size 16384
r "$P office 10.0.0.100 tcp 8088 10.0.0.100 tcp 9200"
r 'mkdir -p /tmp/www; echo portal-page > /tmp/www/index.html; uhttpd -p 10.40.1.1:19443 -p 10.40.1.1:19080 -h /tmp/www'
EACH=$(r "nft list table inet oc_office_limits" 2>/dev/null | sed -n 's/.*: \([0-9]*\) each, .*/\1/p'); echo "note: an engineer may have ${EACH:-any number of} connections"

echo "== one device holds all it can, TCP and UDP"
F=$(full); rm -f /tmp/stop.h; probes
ns e1 $L hold 9000 192.0.2.1 9200 /tmp/stop.h > /tmp/h1 & H=$!
for _ in $(seq 1 60); do grep -q opened /tmp/h1 && break; sleep 1; done
ns e1 $L udp 6000 192.0.2.254 9200 > /tmp/u1
T=$(table); echo "note: $(cat /tmp/h1 /tmp/u1 | tr '\n' ' '), the table has $T of 16384"
probed "one device at its limit"
want "the table was never full" "^$F$" "$(full)"; [ "$T" -lt 8200 ] && ok "the table has $T entries, half is free" || bad "the table has $T of 16384 entries"
want "DNS at the limit" '^50$' "$(ns e1 python3 -c 'import sys; sys.path.insert(0,"/lab"); import eng; print(sum(bool(eng.resolve("whoami.test", tries=1)) for _ in range(50)))')"
want "a new connection at the limit" '^refused' "$(ns e1 $E try tcp 192.0.2.1 9200)"
page() { ns e1 curl -s -m 3 "http://10.40.1.1:$1/" || echo "curl=$?"; }
want "the portal at the limit" '^portal-page$' "$(page 443)"; want "its plain port" '^portal-page$' "$(page 80)"
r "$P ensure 1; nft flush chain inet oc_office_limits room; $P inspect 1; $P ensure 1; $P inspect 1" 2>/dev/null
want "after the rules were loaded again" '^refused' "$(ns e1 $E try tcp 192.0.2.1 9200)"
touch /tmp/stop.h; wait $H; O=$(sed -n 's/opened=\([0-9]*\).*/\1/p' /tmp/h1)
want "what was open stayed open" "still-open=$O$" "$(tail -1 /tmp/h1)"; sleep 1
echo "== UDP alone"
r "$P block 1; $P open 1" 2>/dev/null
# fewer than 512, because the kernel forgets only some of the ended ones at a time
want "UDP up to the limit" 'sent=2000 answered=(2[0-9][0-9]|[34][0-9][0-9]|50[0-9]|51[0-2])$' "$(ns e1 $L udp 2000 192.0.2.254 9200)"
echo "== short connections, 500 a second, from the same device"
F=$(full); probes; ns e1 $L short 500 25 192.0.2.1 9200 > /tmp/s1; T=$(table); echo "note: $(cat /tmp/s1), the table has $T"
probed "a flood of short ones"; want "the table was never full" "^$F$" "$(full)"
echo "== a gate that closes and opens, a network that goes and comes back"
r "$P block 1; $P open 1" 2>/dev/null; want "open again, still counted for the short ones" 'refused=[5-9][0-9]$' "$(ns e1 $L short 100 1 192.0.2.1 9200)"
r "$P remove 1; $P ensure 1; $P open 1" 2>/dev/null; want "made again: a new beginning" '^open' "$(ns e1 $E try tcp 192.0.2.1 9200)"
want "counters that were left" '^0$' "$(r "$P remove 1 2>/dev/null; nft list table inet oc_office_limits | grep -c oceng1")"

echo "== the limits are made again while connections are open"
r "$P ensure 1; $P open 1" 2>/dev/null
again() { # again <label> <how>: 250 open connections are counted again, though 100 are allowed now
   rm -f /tmp/stop.a*; ns e1 $L hold 250 192.0.2.1 9200 /tmp/stop.a > /tmp/a1 & local o h=$!; sleep 4
   r "$2; $P ensure 1; $P inspect 1" 2>/dev/null; touch /tmp/stop.a.tick; sleep 2
   want "$1: a new one" '^refused' "$(ns e1 $E try tcp 192.0.2.1 9200)"; want "$1: and UDP" 'answered=0$' "$(ns e1 $L udp 20 192.0.2.254 9200)"
   want "$1: engineer 2" '^open' "$(ns e2 $E try tcp 192.0.2.1 9200)"
   touch /tmp/stop.a; wait $h; want "$1: those that were open" 'still-open=2[0-9][0-9]$' "$(tail -1 /tmp/a1)"
   # each attempt makes the kernel look at eight ended ones
   for _ in $(seq 1 30); do o=$(ns e1 $E try tcp 192.0.2.1 9200); [[ $o == open* ]] && break; sleep 0.1; done; want "$1: when they are closed" '^open' "$o"
}
again "other numbers" 'sed -i "/office office/a\\	option max_connections 100" /etc/config/oc-office'
r 'sed -i "/max_connections/d" /etc/config/oc-office'; r "$P ensure 1; $P block 1; $P open 1" 2>/dev/null
again "the table was deleted" 'sed -i "/office office/a\\	option max_connections 100" /etc/config/oc-office; nft delete table inet oc_office_limits'
r 'sed -i "/max_connections/d" /etc/config/oc-office'

echo "== ten engineers at their limit at once"
ALL="1 2 3 4 5 6 7 8 9 10"; for n in 3 4 5 6 7 8 9 10; do tagged e$n $((400 + n)) 10.40.$n.50/24 10.40.$n.1; done
size 16384; F=$(full); rm -f /tmp/stop.h /tmp/h.*; probes; H=
for n in $ALL; do [ $n -lt 3 ] && to=192.0.2.1 || to=10.0.0.100 # the others have no core here: office connections
   ns e$n $L hold 2500 $to 9200 /tmp/stop.h > /tmp/h.$n & H="$H $!"; done
sleep 5; for n in $ALL; do ns e$n $L udp 1500 192.0.2.254 9200 > /tmp/u.$n & H="$H $!"; done
for _ in $(seq 1 90); do [ "$(cat /tmp/h.* | grep -c opened)" = 10 ] && break; sleep 1; done; sleep 2
T=$(table); echo "note: $(cat /tmp/h.* | tr '\n' ' '), the table has $T of 16384"
probed "all at their limit" no; want "the table was never full" "^$F$" "$(full)"; [ "$T" -lt 9600 ] && ok "the table has $T entries" || bad "the table has $T of 16384 entries"
want "the portal's name or DNS of an engineer" '^[0-9.]+$' "$(ns e2 python3 -c 'import sys; sys.path.insert(0,"/lab"); import eng; print(eng.resolve("whoami.test"))')"
touch /tmp/stop.h; wait $H
want "the router's own setting" '^16384$' "$(r 'cat /proc/sys/net/netfilter/nf_conntrack_max')"
r 'nft list table inet oc_office_limits | grep "counter packets"'
echo "DONE fails=$FAILS"
