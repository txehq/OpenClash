#!/bin/bash
# router: what the rest of the router sees of it: nothing. DHCP, the portal, refusals, removal.
. /lab/lib.sh
cores_up 60; put; clients
r 'uci -q delete dhcp.lan.ignore; uci set dhcp.lan=dhcp; uci set dhcp.lan.interface=lan; uci set dhcp.lan.start=100; uci set dhcp.lan.limit=50; uci set dhcp.lan.leasetime=1h; uci set dhcp.lan.force=1; uci commit dhcp; /etc/init.d/dnsmasq restart'; sleep 20
rm -f /tmp/cont.json*; ip netns exec ocA python3 /src/multi-instance/host/cont.py 10.0.0.1 7874 /tmp/cont.json > /tmp/cont.log 2>&1 &
sleep 6
# instance 1's watchdog adds the WAN's address to its own list about a minute after the boot
for _ in $(seq 1 45); do r 'nft list set inet fw4 localnetwork' | grep -q 203.0.113 && break; sleep 2; done
for _ in $(seq 1 10); do snap /tmp/s0; sleep 4; snap /tmp/s0b; cmp -s /tmp/s0 /tmp/s0b && break; done
cmp -s /tmp/s0 /tmp/s0b && ok "the router is at rest" || bad "not at rest: $(diff /tmp/s0 /tmp/s0b | head -5)"
base() { r 'nft -s list chain inet fw4 input; nft -s list chain inet fw4 forward' | grep -v 'OpenClash\|openclash\|\[oc1'; }
echo "== refused before the first change"
r 'ip link add link br-lan name other type vlan id 401'; snap /tmp/a; want "a VLAN in use" '^error: VLAN 401 on br-lan is already used' "$(r "$P ensure 1" 2>/dev/null)"; snap /tmp/b
cmp -s /tmp/a /tmp/b && ok "and nothing changed" || bad "changed: $(diff /tmp/a /tmp/b | head -5)"; r 'ip link del other'
r 'uci set firewall.@defaults[0].auto_includes=0; uci commit firewall'; snap /tmp/a; want "auto_includes=0" '^error: the firewall is set to ignore' "$(r "$P ensure 1" 2>/dev/null)"; snap /tmp/b
cmp -s /tmp/a /tmp/b && ok "and nothing changed" || bad "changed: $(diff /tmp/a /tmp/b | head -5)"; r 'uci delete firewall.@defaults[0].auto_includes; uci commit firewall'
echo "== on"
snap /tmp/s1; base > /tmp/f0
r "$P ensure 1; $P open 1; $P ensure 2; $P open 2; $P ensure 1; $P inspect 1; $P office 10.0.0.100 tcp 8088"
snap /tmp/s2; base > /tmp/f1; diff /tmp/s1 /tmp/s2 | grep '^[<>]' | grep -v 'oc_office' > /tmp/d
echo "removed or changed lines: $(grep -c '^<' /tmp/d)"; grep '^<' /tmp/d | head
want "lines that went away with turning it on" '^0$' "$(grep '^<' /tmp/d | grep -vc '"running"\|^< [0-9]*$')"
sed -n '/^== nft/,/^== routes/p' /tmp/s2 | sed '/^table inet oc_office/,/^}/d' > /tmp/n2; sed -n '/^== nft/,/^== routes/p' /tmp/s1 > /tmp/n1
want "new lines in the rest of the ruleset" '^3$' "$(diff /tmp/n1 /tmp/n2 | grep -c '^[<>]')"; diff /tmp/n1 /tmp/n2
r "nft -a list chain inet fw4 input | grep oc-office; nft -a list chain inet fw4 forward | grep -n 'oc-office\|Handle forw'"
want "the check of the numbers finds nothing wrong with our own" '^$' "$(r "$P clashes" 2>/dev/null)"
r 'nft add table inet octest; nft add chain inet octest c; nft add rule inet octest c meta mark 0x14007 accept; ip rule add pref 900 fwmark 0x24000 lookup main'
want "and finds the marks of a core and of passed packets" 'mark 0x14007 is used.*mark 0x24000 is used|mark 0x24000 is used.*mark 0x14007 is used' "$(r "$P clashes" 2>/dev/null | tr '\n' ' ')"
r 'nft delete table inet octest; ip rule del pref 900'
echo "== DHCP"
want "e1 by DHCP" 'offers=1 servers=10.40.1.1 address=10.40.1.[0-9]+ router=10.40.1.1 dns=10.40.1.1 acks=1 type=5' "$(ns e1 python3 /lab/dhcp.py eth0)"
want "e2 by DHCP" 'offers=1 servers=10.40.2.1 address=10.40.2' "$(ns e2 python3 /lab/dhcp.py eth0)"
want "a LAN client gets nothing of it" 'offers=1 servers=10.0.0.1 ' "$(ns ocA python3 /lab/dhcp.py eth0 8) " # dnsmasq first pings the address for 3 s
r 'logread | grep -i "dnsmasq-dhcp" | tail -6; netstat -lnup | grep ":67 "; cat /tmp/dhcp.leases | wc -l; ls -la /var/run/oc-office/net'
want "the name of the gateway's DNS for e1" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
want "connected devices of e1" '^devices: 1$' "$(r "$P devices 1")"; want "a network that is not there has no number" 'error' "$(r "$P devices 9" 2>&1)"
echo "== a DHCP server that dies comes back; the shared one is not touched"
r 'kill -9 $(cat /var/run/oc-office/net/oceng1.pid); sleep 7'; want "inspect" 'complete: true' "$(r "$P inspect 1" 2>/dev/null)"
want "e1 by DHCP again" 'offers=1 servers=10.40.1.1' "$(ns e1 python3 /lab/dhcp.py eth0)"
echo "== portal"
r 'touch /etc/config/oc-office; cp /etc/config/oc-office /tmp/oco; printf "config office office\n\toption portal_host portal.office.test\nconfig portal portal\n\toption enabled 1\n" > /etc/config/oc-office'
want "inspect sees the new setting" 'complete: false' "$(r "$P inspect 1" 2>/dev/null)"
r "$P ensure 1; $P ensure 2; $P inspect 1; $P state 1"
r 'mkdir -p /tmp/www; echo portal-page > /tmp/www/index.html; for s in 1 2; do uhttpd -p 10.40.$s.1:19443 -p 10.40.$s.1:19080 -h /tmp/www; done'
page() { ns "$1" curl -s -m 3 "http://$2/" || echo "curl=$?"; }
portal() { # portal <label> <page yes|no> <net yes|no>
   local n=curl m=no-dns; [ "$2" = yes ] && n=portal-page; [ "$3" = yes ] && m=exit=127.0.1.11
   want "$1: page on 80" "$n" "$(page e1 10.40.1.1:80)"; want "$1: page on 443" "$n" "$(page e1 10.40.1.1:443)"
   want "$1: internet" "$m" "$(ns e1 $E get whoami.test)"; want "$1: office" "$([ "$3" = yes ] && echo '^open' || echo 'refused|reset|timeout')" "$(ns e1 $E try tcp 10.0.0.100 8088)"
   want "$1: LuCI's own port" 'refused|reset|timeout' "$(ns e1 $E try tcp 10.0.0.1 80)"
   want "$1: the port itself" curl "$(page e1 10.40.1.1:19443)"
}
portal online yes yes
ns e1 python3 /lab/ticker.py client 10.40.1.1 443 1 >/dev/null 2>&1
r "$P portal 1; $P state 1"; portal stopped yes no
q() { ns "$1" dig +time=2 +tries=1 @"$2" "$3" "$4" | grep -E 'status:|^[a-z].*IN' | tr '\n' ' '; }
want "the portal's name" 'NOERROR.*portal.office.test\.[[:space:]]+5.*10.40.1.1' "$(q e1 10.40.1.1 portal.office.test A)"
want "the portal's name at another server" '10.40.1.1' "$(q e1 198.51.100.53 portal.office.test A)"
want "another name" REFUSED "$(q e1 10.40.1.1 whoami.test A)"; want "another name over TCP" REFUSED "$(q e1 10.40.1.1 whoami.test A +tcp)"
want "e2 reads the page of e1" 'curl' "$(page e2 10.40.1.1:443)$(page e2 10.40.1.1:19443)"
want "LAN to the portal's ports" 'curl.*curl' "$(page ocA 10.40.1.1:19443)$(page ocA 10.40.1.1:443)"
want "e2 is not disturbed" 'exit=127.0.1.12' "$(ns e2 $E get whoami.test)"
r "$P block 1; $P state 1"; portal suspended no no
want "suspended: no name" 'no|^$' "$(q e1 10.40.1.1 portal.office.test A)"
r "$P open 1"; r 'cp /tmp/oco /etc/config/oc-office; [ -s /etc/config/oc-office ] || rm /etc/config/oc-office; killall uhttpd; /etc/init.d/uhttpd start; '"$P ensure 1; $P portal 1"
want "portal turned off: PortalOnly is closed" curl "$(page e1 10.40.1.1:443)"
r "$P open 1"
echo "== removal"
ns e2 $E stream /tmp/stop.s > /tmp/stream.e2 & sleep 2; r "$P remove 1; $P remove 1; $P inspect 1; $P inspect 2"; sleep 2; touch /tmp/stop.s; sleep 1; streams_ok 1 e2
r "$P remove 2"; sleep 1; snap /tmp/s3
sed -i '/uhttpd/d; /^.var.run.oc-office$/d' /tmp/s1 /tmp/s3; for f in /tmp/s1 /tmp/s3; do sed '/^== nft/,/^== routes/{/OpenClash\|openclash\|\[oc/d}' $f > $f.x; done
cmp -s /tmp/s1.x /tmp/s3.x && ok "the router is as before" || bad "different: $(diff /tmp/s1.x /tmp/s3.x | head -20)"
cat /tmp/cont.json; want "the LAN client of instance 1 lost nothing" '"tcp_resets": 0.*"udp_lost": 0' "$(cat /tmp/cont.json)"; echo
r "$P ensure 1; $P open 1; $P ensure 2; $P off"; snap /tmp/s4; sed -i '/uhttpd/d; /^.var.run.oc-office$/d' /tmp/s4; sed '/^== nft/,/^== routes/{/OpenClash\|openclash\|\[oc/d}' /tmp/s4 > /tmp/s4.x
cmp -s /tmp/s1.x /tmp/s4.x && ok "off: the router is as before" || bad "off: different: $(diff /tmp/s1.x /tmp/s4.x | head)"
echo "== reloads, after the rest: they disturb the clients of instance 1 by themselves"
r "$P ensure 1; $P open 1; $P ensure 2"; base > /tmp/f1
r 'fw4 -q reload'; base > /tmp/f2; cmp -s /tmp/f1 /tmp/f2 && ok "a reload gives the same chains" || bad "a reload differs: $(diff /tmp/f1 /tmp/f2)"
want "after the reload" 'complete: true' "$(r "$P inspect 1; $P inspect 2" 2>/dev/null | sort -u)"
echo "== network restart"
r '/etc/init.d/network reload; sleep 3'; want "after a network reload" 'complete: true' "$(r "$P inspect 1" 2>/dev/null)"
echo "DONE fails=$FAILS"
