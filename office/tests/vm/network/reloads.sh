#!/bin/bash
# reloads: fw4 reload, firewall restart, WAN reconnect, network reload, under live traffic
. /lab/lib.sh
cores_up 60; install; r "$P open 1; $P open 2"; clients
# the capture must be able to see a leak: the router itself sends one packet to the canary network
T=$(($(date +%s) - 1)); r 'ping -c1 -W1 198.51.100.200 >/dev/null 2>&1'; sleep 3
python3 /lab/wan.py /work/wan.pcap "$T" | grep -q 'LEAK 1 icmp 198.51.100.200' && ok "control: the capture sees a direct packet" || bad "control: capture is blind"
sleep 2; T=$(date +%s)
step() { # step <label> <seconds> <command>
   start_load e1 e2
   echo "== $1"; r "setsid sh -c '$3' </dev/null >/tmp/step.out 2>&1; cat /tmp/step.out"
   sleep "$2"; stop_load e1 e2; streams_ok 3 e1 e2; wan "$1" "$T0"
}
r 'nft monitor > /tmp/mon 2>/dev/null & echo $! > /tmp/mon.pid'
step "three full fw4 reloads" 4 'for i in 1 2 3; do fw4 -q reload; sleep 1; done; nft list chain inet fw4 input | grep -c oc-office'
step "firewall restart" 6 '/etc/init.d/firewall restart; nft list tables | tr "\n" " "'
udp() { for n in "$@"; do grep -qE 'udp sent=[0-9]+ answered=0' /tmp/stream.$n && bad "$n UDP never answered" || ok "$n UDP: $(grep -o 'udp.*' /tmp/stream.$n)"; done; }
udp e1 e2
echo "== WAN down and up, next to a direct connection of the router itself"
start_load e1 e2
r '(sleep 100 | nc 203.0.113.2 8098 > /tmp/own) >/dev/null 2>&1 </dev/null & sleep 2.2; echo "own connection: $(grep -c tick /tmp/own) lines before"; ifdown wan; sleep 3; ifup wan'
sleep 40; stop_load e1 e2; udp e1 e2
echo "TCP of e1, e2: $(cat /tmp/stream.e1 | cut -c1-60); $(cat /tmp/stream.e2 | cut -c1-60)"
r 'echo "own direct connection of the router: $(grep -c tick /tmp/own) lines, the last $(($(date +%s) - $(date -r /tmp/own +%s))) s ago, still connected: $(pidof nc | wc -w)"'
want "e1 after the reconnect" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
wan "WAN down and up" "$T0"
step "network reload" 8 '/etc/init.d/network reload; sleep 1; ip rule | grep -c oceng'
inst1 end
echo "DONE fails=$FAILS"
