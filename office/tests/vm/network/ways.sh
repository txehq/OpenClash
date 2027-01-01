#!/bin/bash
# ways: what reaches a core's ports, and where a core can go. Here the cores listen on every address.
. /lab/lib.sh
cores_up 60; sleep 12
# as package instances does: the core's own mark; here straight in the running configuration
r 'for n in 11 12; do sed -i "1a routing-mark: $((0x14000 + n - 10))" /etc/openclash_$n/e.yaml; sed -i "s/^- IP-CIDR,192.0.2.250\/32,DIRECT/&\n- IP-CIDR,0.0.0.0\/1,DIRECT\n- IP-CIDR,192.0.2.0\/24,DIRECT/" /etc/openclash_$n/e.yaml; done; kill -9 $(for p in $(pidof clash); do tr "\0" " " < /proc/$p/cmdline | grep -q "openclash_1[12] " && echo $p; done)'
sleep 3; cores_up 60; install; r "$P open 1; $P open 2"; clients
echo "== the ports of the cores from elsewhere"
r 'ip link add link br-lan name wg0 type vlan id 902; ip addr add 10.77.0.1/24 dev wg0; ip link set wg0 up; ip -6 addr add 2001:db8:7::1/64 dev br-lan nodad
   uci set firewall.@defaults[0].input=ACCEPT; fw4 -q reload; uci revert firewall'
tagged vp 902 10.77.0.5/24 10.77.0.1; ip -n ocA -6 addr add 2001:db8:7::5/64 dev eth0 nodad; sleep 2
r 'netstat -lntu | grep ":200[12]" | head -8'
for c in ocA:LAN:10.0.0.1 vp:VPN:10.77.0.1 ocA:IPv6:2001:db8:7::1; do
   n=${c%%:*}; l=${c#*:}; g=${l#*:}; l=${l%%:*}
   want "control: $l reaches the router" '^open|^closed|^reset' "$(ns $n python3 /lab/reach.py tcp $g 22)"
   for p in 20010 20011 20012 20013 20016 20023; do want "$l to $g port $p" 'refused|timeout|reset' "$(ns $n python3 /lab/reach.py tcp $g $p)"; done
   want "$l to $g port 20014, DNS over UDP" 'timeout|refused' "$(ns $n python3 /lab/reach.py dns $g 20014)"
done
want "instance 1 for the LAN as before" '^open' "$(ns ocA python3 /lab/reach.py tcp 10.0.0.1 9090)"
want "the router itself to a core" '200' "$(r 'curl -s -m 3 -o /dev/null -w "%{http_code}" http://127.0.0.1:20016/version')"
want "e1 through its core" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"

echo "== office hosts with public addresses"
ip -n ocA addr add 192.0.2.60/32 dev lo; ip -n ocA addr add 192.0.2.130/25 dev eth0; ip -n ocA addr add 198.18.255.1/32 dev lo
ns ocA python3 -m http.server 8077 >/dev/null 2>&1 & ns ocA python3 -m http.server 8078 --bind 2001:db8:7::5 >/dev/null 2>&1 &
r 'ip addr add 192.0.2.129/25 dev br-lan; ip route add 192.0.2.60/32 via 10.0.0.100'; sleep 1
core() { r "curl -s -m 4 -o /dev/null --socks5 127.0.0.1:20011 http://$1/; echo rc=\$?"; } # a request the core sends by its rule DIRECT
for a in 192.0.2.60 192.0.2.130; do
   want "control: $a serves" 'rc=0' "$(ns ocA curl -s -m 4 -o /dev/null http://$a:8077/; echo rc=$?)"; want "a core to $a" 'rc=[^0]' "$(core $a:8077)"; done
# IPv6, with a packet that has the mark of a core
r 'nft "add table inet octest; add chain inet octest o { type route hook output priority -160; }; add rule inet octest o meta skuid 65534 meta mark set 0x14001"'
v6() { r "start-stop-daemon -S -c nobody -x /usr/bin/curl -- -s -g -m 4 -o /dev/null 'http://[$1]:8078/'; echo rc=\$?"; }
want "control: the router to the IPv6 host" 'rc=0' "$(r "curl -s -g -m 4 -o /dev/null 'http://[2001:db8:7::5]:8078/'; echo rc=\$?")"
want "a core to the IPv6 host" 'rc=[^0]' "$(v6 2001:db8:7::5)"

echo "== the way out changes"
r "$P watch > /tmp/watch.log 2>&1 &"
gates() { r 'for s in ways gates gates6; do nft list set inet oc_office $s | tr -d "\n" | grep -o "elements = .*}[^}]*}" ; done' | tr -s ' \t\n' ' '; }
want "the way out" '"eth1" . 203.0.113.2' "$(gates)"
# a second WAN in a policy table, as mwan3 has them, and a VPN without a gateway
r 'ip link add link br-lan name wan2 type vlan id 903; ip addr add 198.51.100.1/24 dev wan2; ip link set wan2 up; ip route add default via 198.51.100.254 dev wan2 table 2
   ip tuntap add vpn9 mode tun; ip addr add 203.0.113.200/32 dev vpn9; ip link set vpn9 up; ip route add 0.0.0.0/1 dev vpn9 metric 50; ip route add 128.0.0.0/1 dev vpn9 metric 50'; sleep 2
want "three ways out" '"vpn9".*"eth1" . 203.0.113.2.*"wan2" . 198.51.100.254|"vpn9".*"wan2" . 198.51.100.254.*"eth1" . 203.0.113.2' "$(gates)"
r 'ip link del vpn9; ip link del wan2'; sleep 2; want "and one again" '= . "eth1" . 203.0.113.2 . *.. *elem' "$(gates | sed 's/$/elem/;s/elements = { "eth1" . fe80::2 }.*/elem/')"
echo "== a network behind the same gateway as the internet"
led() { r 'nft list chain inet oc_office core | grep "a route leads" | sed "s/.*packets \([0-9]*\).*/\1/" | tr "\n" " "'; } # refused, IPv4 and IPv6
far() { core 192.0.2.250:8099; }
r 'ip addr del 192.0.2.129/25 dev br-lan'; sleep 1.5; want "control: a core to the internet" 'rc=0' "$(far)"
for t in "" "table 77"; do
   r "ip route add 192.0.2.248/29 via 203.0.113.2 dev eth1 $t"; sleep 1.5; want "a route to it ${t:-in the main table}" 'rc=[^0]' "$(far)"
   r "ip route del 192.0.2.248/29 via 203.0.113.2 dev eth1 $t"; sleep 1.5; want "without that route" 'rc=0' "$(far)"
done
r 'ip -6 route add 2001:db8:8::/64 via fe80::2 dev eth1'; sleep 1.5; A=$(led); v6 2001:db8:8::1 >/dev/null; B=$(led); [ "${A#* }" != "${B#* }" ] && ok "IPv6 as well: refused $B" || bad "IPv6: not refused, $A then $B"
r 'ip tuntap add vpn8 mode tun; ip link set vpn8 up; ip route add 0.0.0.0/1 dev vpn8 metric 50; ip route add 128.0.0.0/1 dev vpn8 metric 50; ip route add 198.51.100.128/25 dev vpn8'; sleep 1.5
A=$(led); r 'start-stop-daemon -S -c nobody -x /usr/bin/curl -- -s -m 2 -o /dev/null http://198.51.100.129/' >/dev/null; B=$(led); [ "${A%% *}" != "${B%% *}" ] && ok "behind an interface without a gateway: refused $B" || bad "behind an interface without a gateway: not refused, $A then $B"
r 'ip link del vpn8'; sleep 1.5; want "the internet again" 'rc=0' "$(far)"
echo "== the routes cannot be read"
r 'killall netctl; mkdir -p /tmp/no; printf "#!/bin/sh\nexit 1\n" > /tmp/no/ip; chmod 755 /tmp/no/ip; (PATH=/tmp/no:$PATH /tmp/netctl watch > /tmp/no.log 2>&1 &)'; sleep 2
want "no core gets out" 'rc=[^0]' "$(far)"; want "the log says so" "find the router's ways out" "$(r 'tail -1 /tmp/no.log')"
r 'rm /tmp/no/ip'; sleep 2.5; want "and out again once they can" 'rc=0' "$(far)"; want "the log stops" '^0$' "$(r 'a=$(grep -c . /tmp/no.log); sleep 3; echo $(($(grep -c . /tmp/no.log) - a))')"
echo "== 10,000 routes"
python3 -c 'for i in range(10000): print("route add %d.%d.%d.0/24 via 203.0.113.2 dev eth1 table 100" % (20 + i // 5000 * 2, i % 5000 // 25, i % 25 * 2))' | r 'cat > /tmp/many; ip -batch /tmp/many'
for i in $(seq 1 60); do [ "$(r 'nft list set inet oc_office inside | grep -o "/24" | wc -l')" -gt 9000 ] && break; sleep 0.5; done; echo "note: in the set after about $i half seconds"
want "a core where one of them leads" 'rc=[^0]' "$(core 20.0.0.1:80)"; want "and to the internet" 'rc=0' "$(far)"
T=$(r "$P inspect-all 2" 2>&1 | tail -1); want "the check with so many" '^inspect-all [0-9]{1,3} ms' "$T"
r 'cat /proc/loadavg; ip route flush table 100'; for i in $(seq 1 20); do [ "$(r 'nft list set inet oc_office inside | grep -o "/24" | wc -l')" -lt 20 ] && break; sleep 0.5; done; echo "note: gone after about $i half seconds"
r 'ip addr add 192.0.2.129/25 dev br-lan'
# a router whose only way out is a gateway in the office LAN
ip netns add og; ip link add vog type veth peer name eth0 netns og; ip link set vog master ocbrA up
ip -n og link set lo up; ip -n og link set eth0 up; ip -n og addr add 10.0.0.254/24 dev eth0; ip -n og addr add 100.63.0.9/32 dev lo; ip -n og route add default via 10.0.0.1
ns og python3 -m http.server 8077 >/dev/null 2>&1 &
r 'ip route replace default via 10.0.0.254 dev br-lan'; sleep 2
want "a core through the gateway in the LAN" 'rc=0' "$(core 100.63.0.9:8077)"
want "and not to that gateway itself" 'rc=[^0]' "$(core 10.0.0.254:8077)"
want "nor to a neighbour with a public address" 'rc=[^0]' "$(core 192.0.2.130:8077)"
want "watch" '^$' "$(r 'cat /tmp/watch.log')"; r 'killall netctl'
echo "DONE fails=$FAILS"
