#!/bin/bash
# isolation: isolation, forged packets, and how our table and fw4 combine when one of them is missing
. /lab/lib.sh
cores_up 60; install
r 'ip rule add pref 300 from 10.0.0.0/8 lookup main'; want "a policy rule before ours" 'priority 300 comes before or among' "$(r "$P ensure 1" 2>&1)"; r 'ip rule del pref 300'
# one-way datagrams from the LAN to an engineer's device; answers are not needed to do harm
oneway() { # oneway <label>
   python3 /lab/sniff.py e2 eth0 /tmp/sniff.one 4 & sleep 1
   ns ocA python3 -c 'import socket
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
for i in range(5): s.sendto(b"FORGED one way", ("10.40.2.50", 9999))'
   wait $!; want "$1: datagrams from the LAN that reach e2" '^0$' "$(grep -c FORGED /tmp/sniff.one)"
}
r "$P open 1; $P open 2"; clients
r 'for p in 7777; do (while :; do echo hi | nc -l -p $p; done) >/dev/null 2>&1 & done; uhttpd -f -p 0.0.0.0:8443 -h /www & echo' >/dev/null 2>&1 &
ip netns exec e2 python3 -m http.server 80 --bind 10.40.2.50 >/dev/null 2>&1 &
sleep 2; T=$(date +%s)
t() { ns "$1" $E try "$2" "$3" "$4"; }
NO='refused|reset|timeout|closed-after|OSError'
isolation() { # isolation <label>
   echo "== $1"
   want "e1 to e2's web server" "$NO" "$(t e1 tcp 10.40.2.50 80)"
   want "e1 to the office host, not allowed" "$NO" "$(t e1 tcp 10.0.0.100 8089)"
   want "e1 to LuCI by its gateway" "$NO" "$(t e1 tcp 10.40.1.1 80)"
   want "e1 to LuCI by the LAN address" "$NO" "$(t e1 tcp 10.0.0.1 80)"
   want "e1 to ssh" "$NO" "$(t e1 tcp 10.40.1.1 22)"
   want "e1 to its core's redirect port" "$NO" "$(t e1 tcp 10.40.1.1 20012)"
   want "e1 to its core's proxy port" "$NO" "$(t e1 tcp 10.40.1.1 20013)"
   want "e1 to its core's API" "$NO" "$(t e1 tcp 10.40.1.1 20016)"
   want "e1 to instance 1's proxy port" "$NO" "$(t e1 tcp 10.0.0.1 7893)"
   want "e1 to another's fake-IP" "$NO" "$(t e1 tcp 198.19.8.4 8099)"
   want "e1 to UDP of the router" timeout "$(t e1 udp 10.40.1.1 20014)"
   want "ping the gateway" '100% packet loss|no-ping' "$(ns e1 python3 /lab/ping.py 10.40.1.1)"
   want "ping the office host" 'no-ping' "$(ns e1 python3 /lab/ping.py 10.0.0.100)"
   want "office host to e2" "$NO" "$(t ocA tcp 10.40.2.50 80)"
}
isolation "both tables in place"
want "allowed service" open "$(t e1 tcp 10.0.0.100 8088)"
want "own exit" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
echo "== forged"
python3 /lab/sniff.py ocA eth0 /tmp/sniff.ocA 14 & python3 /lab/sniff.py e2 eth0 /tmp/sniff.e2 14 & sleep 1
ns e1 python3 /lab/forge.py eth0 10.40.1.1
ns ocA python3 /lab/forge.py eth0 10.0.0.1
sleep 13; wait %python3 2>/dev/null
for n in ocA e2; do want "forged packets that reach $n" '^0$' "$(grep -c FORGED /tmp/sniff.$n)"; head -3 /tmp/sniff.$n; done
r 'nft list table inet oc_office | grep -E "forged|IPv6" | sed "s/^[\t ]*//"'
want "router answers IPv6 of an engineer" 'none' "$(ns e1 python3 /lab/ping.py six)"
wan "isolation and forged" "$T"
echo "== fw4 set to accept everything"
r 'uci set firewall.@defaults[0].input=ACCEPT; uci set firewall.@defaults[0].forward=ACCEPT; uci set firewall.@defaults[0].output=ACCEPT; fw4 -q reload; uci revert firewall; nft list chain inet fw4 forward | grep policy'
isolation "fw4 accepts everything"
echo "== our table deleted, fw4 accepts everything"
T=$(date +%s); r 'nft delete table inet oc_office'
ns e1 $E hammer /tmp/stop.h > /tmp/h 2>&1 & sleep 4; touch /tmp/stop.h
want "e1 to the internet" "$NO" "$(t e1 tcp 198.51.100.9 80)"
want "e1 to the office host" "$NO" "$(t e1 tcp 10.0.0.100 8088)"
want "e1 to e2" "$NO" "$(t e1 tcp 10.40.2.50 80)"
echo "note: LuCI by the gateway in this state: $(t e1 tcp 10.40.1.1 80)"
wan "table deleted, permissive fw4" "$T"
oneway "table deleted"
echo "== our table deleted, fw4 as configured"
r 'fw4 -q reload; sleep 1'
want "e1 to LuCI by its gateway" "$NO" "$(t e1 tcp 10.40.1.1 80)"
want "e1 to DNS" "no-dns" "$(ns e1 $E get whoami.test)"
echo "== firewall stopped (every table deleted)"
T=$(date +%s); rm -f /tmp/stop.h; r '/etc/init.d/firewall stop; nft list tables | wc -l'
ns e1 $E hammer /tmp/stop.h > /tmp/h 2>&1 & sleep 4; touch /tmp/stop.h
want "e1 to the internet" "$NO" "$(t e1 tcp 198.51.100.9 80)"
echo "note: LuCI by the gateway in this state: $(t e1 tcp 10.40.1.1 80)"
wan "firewall stopped" "$T"
oneway "firewall stopped"
echo "DONE fails=$FAILS"
