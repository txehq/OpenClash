#!/bin/bash
# gateway-address: an engineer's gateway address from everywhere else; the cores' own mark
. /lab/lib.sh
cores_up 60; sleep 12
# as the office's Instances part will: the core's own mark; here straight in the running configuration
r 'for n in 11 12; do sed -i "1a routing-mark: $((0x14000 + n - 10))" /etc/openclash_$n/e.yaml; sed -i "s/^- IP-CIDR,192.0.2.250\/32,DIRECT/&\n- IP-CIDR,10.0.0.0\/8,DIRECT\n- IP-CIDR,127.0.0.0\/8,DIRECT/" /etc/openclash_$n/e.yaml; grep -n "routing-mark\|,DIRECT" /etc/openclash_$n/e.yaml; done; kill -9 $(for p in $(pidof clash); do tr "\0" " " < /proc/$p/cmdline | grep -q "openclash_1[12] " && echo $p; done)'
sleep 3; cores_up 60
install; r "$P open 1; $P open 2"; clients
echo "== other networks of the router, all of them allowed everything by fw4"
r 'n=900; for x in docker0:172.31.0 wg0:10.77.0 wan2:172.30.0; do n=$((n + 1)); i=${x%%:*}; ip link add link br-lan name $i type vlan id $n; ip addr add ${x#*:}.1/24 dev $i; ip link set $i up; done
   uci set firewall.@defaults[0].input=ACCEPT; uci set firewall.@defaults[0].forward=ACCEPT; uci add_list firewall.@zone[1].device=wan2; uci set firewall.@zone[1].input=ACCEPT; fw4 -q reload; uci revert firewall'
tagged dk 901 172.31.0.5/24 172.31.0.1; tagged vp 902 10.77.0.5/24 10.77.0.1; tagged w2 903 172.30.0.5/24 172.30.0.1
sleep 2; T=$(date +%s)
for c in "ocA:LAN:10.0.0.1" "dk:Docker:172.31.0.1" "vp:VPN:10.77.0.1" "w2:WAN:172.30.0.1" "e2:engineer2:"; do
   IFS=: read -r n l g <<< "$c"
   [ -n "$g" ] && want "control: $l reaches the router itself" '^(open|refused|closed-after-connect)$' "$(ns $n $E try tcp $g 22)"
   for p in 20012 20014 80; do want "$l to the gateway of e1, TCP $p" 'timeout|refused|reset' "$(ns $n $E try tcp 10.40.1.1 $p)"; done
   want "$l to the gateway of e1, DNS over UDP" timeout "$(ns $n $E try udp 10.40.1.1 20014)"
   want "$l pings the gateway of e1" no-ping "$(ns $n python3 /lab/ping.py 10.40.1.1)"
done
r 'nft list chain inet oc_office prerouting | grep elsewhere'
want "e1 still works" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
want "e1 UDP" open "$(ns e1 $E try udp 192.0.2.97 8097)"
echo "== the cores' mark: instance 1 as the router's own proxy, mwan3- and Tailscale-like policy rules"
r 'uci set openclash.config.router_self_proxy=1; uci commit openclash; /etc/init.d/openclash restart >/dev/null 2>&1; i=0; while [ $i -lt 60 ] && ! tail -n 3 /tmp/openclash.log | grep -q "Start Successful"; do sleep 1; i=$((i + 1)); done; sleep 5
   ip rule add pref 1000 fwmark 0x100/0x3f00 unreachable; ip rule add pref 1001 fwmark 0x40000/0xff0000 unreachable; ip rule add pref 1002 fwmark 0x80000/0xff0000 unreachable'
want "e1 exit" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
want "e2 exit" 'exit=127.0.1.12' "$(ns e2 $E get whoami.test)"
want "e1 direct rule" 'exit=192.0.2.250' "$(ns e1 curl -s -m 5 http://192.0.2.250:8099/d)"
want "e1 UDP" open "$(ns e1 $E try udp 192.0.2.97 8097)"
want "exits of 11 and 12 in instance 1's log" '^0$' "$(r 'grep -c "192.0.2.250:109" /tmp/openclash.log')"
r 'nft list table inet oc_office | grep -A6 "chain core"'
echo "== a core told to go to private places"
# 127.0.0.1 is not in the list: loopback packets carry no mark, so the rules in the core must refuse it
for a in "10.0.0.100 8089" "10.40.2.1 20012" "10.0.0.1 80"; do
   want "core mark to $a" 'rc=[^0]' "$(r "curl -s -m 3 -o /dev/null --socks5 127.0.0.1:20011 http://$(echo $a | tr ' ' :)/; echo rc=\$?")"
done
wan "gateway-address" "$T"
inst1 end
echo "DONE fails=$FAILS"
