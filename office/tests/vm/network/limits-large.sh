#!/bin/bash
# limits-large: as limits, on a table of 262,144: everybody takes all they can, and half stays free
. /lab/lib.sh
. /lab/limits-lib.sh
begin
ALL="1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16"; put; clients
for n in $ALL; do [ $n -lt 3 ] || tagged e$n $((400 + n)) 10.40.$n.50/24 10.40.$n.1; done
busy() { r 'a=$(head -1 /proc/stat); sleep 6; echo "$a $(head -1 /proc/stat)"' | awk '{ for (i = 2; i <= 9; i++) t += $(i + 11) - $i; printf "%.1f%%", 100 * (t - ($16 - $5)) / t }'; }
given() { r 'nft list table inet oc_office_limits' | sed -n 's/.*: \([0-9]* each, [0-9]* together\).*/\1/p'; }

echo "== new TCP connections of one engineer: 1,024 at once, and then so many a second"
ALL16=$ALL; ALL="1 2"; size 65536; want "a table of 65,536" '^2048 each, 32768 together$' "$(given)"
want "8.5 a second for 20 s" '^ok=1(1[6-9]|2[0-3])[0-9] ' "$(ns e1 $L short 200 20 192.0.2.1 9200)"
# each flow takes two connections of the core; fewer are answered when the core is at its limit first
want "open UDP through a SOCKS5 server" 'sent=2500 answered=(19[0-9]|20[0-5])[0-9]$' "$(ns e2 $L udp 2500 192.0.2.253 9200 1000)"
ALL=$ALL16; size 262144; want "a table of 262,144" '^8192 each, 131072 together$' "$(given)"
r "$P office 10.0.0.100 tcp 9200 10.0.0.100 udp 9200"
# the others begin to open short ones now, as many as they may, until the end
for n in $ALL; do [ $n -lt 3 ] || { ns e$n $L short 40 170 10.0.0.100 9200 > /tmp/s.$n & }; done
F=$(full); probes
want "34 a second for 20 s" '^ok=1[67][0-9][0-9] ' "$(ns e1 $L short 200 20 192.0.2.1 9200)"; probed "a flood"

echo "== one engineer, all through the core"
r "$P remove 1; $P ensure 1; $P open 1" 2>/dev/null; rm -f /tmp/stop.h; probes
ns e1 $L hold 1500 192.0.2.1 9200 /tmp/stop.h > /tmp/h1 & H=$!
for _ in $(seq 1 60); do grep -q opened /tmp/h1 && break; sleep 1; done
ns e1 $L udp 9000 192.0.2.254 9200 > /tmp/u1
# under load the kernel loses count of a few: up to 4% over 8,192 were measured
want "open TCP and UDP together" '^(7[5-9]|8[0-9])[0-9][0-9]$' "$(r 'grep "src=10.40.1.50 .*dport=9200" /proc/net/nf_conntrack | grep -vc "_WAIT\|CLOSE"')"
ns e1 $L short 700 7 192.0.2.1 9200 > /dev/null & B=$(busy); wait $!
echo "note: $(cat /tmp/h1 /tmp/u1 | tr '\n' ' '); 700 attempts a second at the limit, and the others: $B of four CPUs"
probed "one at the limit"; touch /tmp/stop.h; wait $H

echo "== all sixteen"
# closed ones stay for two minutes: until their share is full
for _ in $(seq 1 35); do T=$(table); [ "$T" -gt 57000 ] && break; sleep 2; done; echo "note: with the short ones the table has $T"; probes; H=
# 4,800 new ones a second. Many times that is more than this VM can receive, with no limits too
for n in $ALL; do [ $n -lt 3 ] && to=192.0.2.254 || to=10.0.0.100; ns e$n $L udp 5000 $to 9200 300 > /tmp/u.$n & H="$H $!"; done; wait $H
T=$(table); echo "note: UDP of each: $(sed 's/.*=//' /tmp/u.* | tr '\n' ' '), the table has $T of 262144"
probed "all at their limit" no; want "the table was never full" "^$F$" "$(full)"
# what is free: half, less what the router and the LAN have themselves
[ "$T" -lt 132000 ] && ok "the table has $T entries, half is free" || bad "the table has $T of 262144 entries"
[ "$T" -gt 110000 ] && ok "and they did try" || bad "only $T entries: this proves nothing"
U=$(sed 's/.*=//' /tmp/u.* | awk '{ n += $1 } END { print n }'); [ "$U" -lt 70000 ] && ok "of 80,000 UDP flows $U were let in" || bad "all of them were let in: $U of 80,000"
echo "DONE fails=$FAILS"
