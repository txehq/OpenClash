#!/bin/bash
# owners: what someone else made is never changed, whatever it is called; a check sees all that is
# missing, and waits for nobody
. /lab/lib.sh
cores_up 60; put; at_rest
echo "== things of someone else in our places"
foreign() { # foreign <what> <make> <undo> <say>
   r "$2"; snap /tmp/a; want "$1: the check says so" "$4" "$(r "$P clashes" 2>/dev/null | tr '\n' ' ')"
   want "$1: refused" '^error: .*was not made by the office network' "$(r "$P ensure 1" 2>/dev/null)"
   r "$P remove 1; $P off" 2>/dev/null; snap /tmp/b
   cmp -s /tmp/a /tmp/b && ok "$1: nothing of it changed" || bad "$1: changed: $(diff /tmp/a /tmp/b | head -6)"
   r "$3"
}
foreign "an interface" 'ip link add link br-lan name oceng1 type vlan id 777; ip addr add 172.29.0.1/24 dev oceng1; ip link set oceng1 up; ip route add 172.28.0.0/16 via 172.29.0.9' 'ip link del oceng1' 'interface oceng1 exists'
foreign "a firewall table" 'nft "add table inet oc_office; add chain inet oc_office x { type filter hook input priority 9; }; add rule inet oc_office x counter"' 'nft delete table inet oc_office' 'table inet oc_office exists'
foreign "the table of the limits" 'nft add table inet oc_office_limits' 'nft delete table inet oc_office_limits' 'table inet oc_office_limits exists'
foreign "a route table" 'ip route add 172.27.0.0/16 dev br-lan table 16385' 'ip route flush table 16385' 'route table 16385'
r 'ip rule add pref 401 iif oceng1 lookup 77'; snap /tmp/a; want "a policy rule" '^error: the policy rule with priority 401' "$(r "$P ensure 1" 2>/dev/null)"; r "$P off" 2>/dev/null; snap /tmp/b
cmp -s /tmp/a /tmp/b && ok "a policy rule: nothing changed" || bad "a policy rule: $(diff /tmp/a /tmp/b | head -6; wc -l /tmp/a /tmp/b; diff /tmp/a /tmp/b | tail -20)"; r 'ip rule del pref 401'
echo "== a name like ours, on a slot nobody has"
r 'ip link add link br-lan name oceng99 type vlan id 499; ip addr add 172.29.9.1/24 dev oceng99; ip link set oceng99 up; uci set firewall.@defaults[0].input=ACCEPT; fw4 -q reload; uci revert firewall'
tagged x99 499 172.29.9.5/24 172.29.9.1; X="ns x99 python3 /lab/reach.py tcp 172.29.9.1 22"; sleep 6
want "its client reaches the router" '^open' "$($X)"
want "the check says so" 'interface oceng99 exists' "$(r "$P clashes" 2>/dev/null | tr '\n' ' ')"; want "nobody gets a network" '^error: .*interface oceng99' "$(r "$P ensure 1" 2>/dev/null)"
r 'ip link set oceng99 down; ip link del oceng99'; r "$P ensure 1; $P open 1" 2>/dev/null
r 'ip link add link br-lan name oceng99 type vlan id 499; ip addr add 172.29.9.1/24 dev oceng99; ip link set oceng99 up'; sleep 1
want "it comes later: its client still reaches the router" '^open' "$($X)"
r "nft delete table inet oc_office; $P ensure 1" 2>/dev/null; want "a network is put right beside it" 'complete: true' "$(r "$P inspect 1" 2>/dev/null)"; want "and the client is still fine" '^open' "$($X)"
r "$P off" 2>/dev/null; want "turned off: it is left" 'oceng99' "$(r 'ip -br link show oceng99')"; r 'ip link del oceng99'
echo "== a table of someone else with our sets in it"
r 'nft -f -' <<'N'
table inet oc_office {
	set cidrs { type ipv4_addr; flags interval; elements = { 10.0.0.0/24 }; }
	set office { type ipv4_addr . inet_proto . inet_service; elements = { 192.0.2.1 . tcp . 80 }; }
	set src { type ifname . ipv4_addr; flags interval; elements = { "oceng1" . 10.0.0.0/24 }; }
	set gateways { type ifname . ipv4_addr; elements = { "oceng1" . 10.0.0.1 }; }
	set open { type ifname; }
	set portal { type ifname; elements = { "oceng1" }; }
	set ways { type ifname; elements = { "tun5" }; }
	set gates { type ifname . ipv4_addr; }
	set gates6 { type ifname . ipv6_addr; }
}
N
ns ocA python3 -c 'import socket, time
s = socket.socket(); s.bind(("10.0.0.100", 45678)); s.connect(("10.0.0.1", 22)); s.recv(99); time.sleep(60)' & sleep 1
held() { r 'grep -c "src=10.0.0.100 dst=10.0.0.1 sport=45678 " /proc/net/nf_conntrack'; }
want "control: an idle connection of the LAN" '^1$' "$(held)"; snap /tmp/a
r "$P watch & W=\$!; sleep 1; $P open 1; $P block 1; $P office 192.0.2.7 tcp 80; $P remove 1; $P off; kill \$W" >/dev/null 2>&1; snap /tmp/b
cmp -s /tmp/a /tmp/b && ok "nothing of it changed" || bad "changed: $(diff /tmp/a /tmp/b | head -6)"; want "and the connection is there" '^1$' "$(held)"; r 'nft delete table inet oc_office'
echo "== our protocol number on rules and routes of someone else"
r 'ip rule add pref 7000 fwmark 0x77 lookup 77 protocol 204; ip rule add pref 406 to 192.0.2.0/24 prohibit protocol 204; ip rule add pref 404 iif lo to 10.40.1.0/28 lookup main protocol 204; ip route add 172.27.0.0/16 dev br-lan table 77 proto 204'; snap /tmp/a
want "the check says so" 'priority 7000 .*204' "$(r "$P clashes" 2>/dev/null | tr '\n' ' ')"
r "$P ensure 1" 2>/dev/null; want "a network beside them" 'complete: true' "$(r "$P inspect 1" 2>/dev/null)"; r "$P remove 1; $P ensure 1; $P off" 2>/dev/null; snap /tmp/b
cmp -s /tmp/a /tmp/b && ok "they are as they were" || bad "changed: $(diff /tmp/a /tmp/b | head -6)"
r 'ip rule del pref 7000; ip rule del pref 406; ip rule del pref 404; ip route flush table 77; ip route add 172.27.0.0/16 dev br-lan table 16385 proto 204'
want "a route in an engineer's table" '^error: the route 172.27.0.0/16 in route table 16385' "$(r "$P ensure 1" 2>/dev/null)"; r "$P remove 1; $P off" 2>/dev/null; want "it stays" '172.27' "$(r 'ip route show table 16385')"; r 'ip route flush table 16385'
echo "== routes that differ from ours in one thing only"
r "$P ensure 1" 2>/dev/null; r 'for w in "metric 100" "tos 0x10" "mtu 1400"; do ip route append local default dev lo table 16385 proto 204 $w; done; ip route append throw 10.40.1.0/24 table 16385 proto 204 metric 100'
want "the check says so" 'route table 16385' "$(r "$P clashes" 2>/dev/null | tr '\n' ' ')"
want "and the network" '^error: the route default in route table 16385 \((metric 100|tos 0x10|metrics )' "$(r "$P ensure 1" 2>/dev/null)"
r "$P remove 1" 2>/dev/null; O=$(r 'ip route show table 16385'); want "ours are gone, the four stay" '^4$' "$(grep -c . <<<"$O")"; want "none without a difference" '^4$' "$(grep -c 'metric 100\|tos 0x10\|mtu 1400' <<<"$O")"
r 'ip route flush table 16385'; r "$P ensure 1" 2>/dev/null; r 'ip route prepend local default dev lo table 16385 proto 204 src 10.0.0.1'
want "one before ours that no command can leave out: nothing is deleted" '^error: .*route default .*prefsrc 10.0.0.1' "$(r "$P remove 1" 2>/dev/null)"; want "it is there" 'src 10.0.0.1' "$(r 'ip route show table 16385')"
r 'ip route del local default dev lo table 16385 proto 204 src 10.0.0.1'; r "$P remove 1; $P off" 2>/dev/null; want "without it ours go too" '^$' "$(r 'ip route show table 16385')"
F=/usr/share/nftables.d/chain-pre/input/zz-oc-office.nft
r "mkdir -p ${F%/*}; echo '# mine' > $F"; want "a file" '^error: the file .* was not made' "$(r "$P ensure 1" 2>/dev/null)"; r "$P off" 2>/dev/null; want "a file: it is still there" '# mine' "$(r "cat $F")"
r "rm $F"; r "$P ensure 1; $P off" 2>/dev/null; want "an empty directory that was there stays" 'input$' "$(r "ls -d ${F%/*}")"
echo "== the check sees what is missing"
r "$P ensure 1; $P ensure 2; $P ensure 3; $P open 2"; P4='ip -4 route del local default dev lo table 16385'
missing() { r "$2"; want "$1" 'complete: false' "$(r "$P inspect 1" 2>/dev/null)"; r "$P ensure 1" >/dev/null 2>&1; want "$1: made again" 'complete: true' "$(r "$P inspect 1" 2>/dev/null)"; }
missing "an entry" 'nft delete element inet oc_office src { oceng1 . 10.40.1.0/24 }'
missing "an entry of the ports" 'nft delete element inet oc_office ports { 20010-20019 }'
missing "a rule" 'nft flush chain inet oc_office forward'
missing "a rule of the limits" 'nft flush chain inet oc_office_limits room'
missing "the table of the limits" 'nft delete table inet oc_office_limits'
missing "a policy rule" 'ip rule del pref 403 iif oceng1'
missing "a route" "$P4"
missing "the address" 'ip addr flush dev oceng1'
missing "the interface" 'ip link del oceng1'
missing "the DHCP server" "ubus call service delete '{\"name\":\"oc-office-dhcp\",\"instance\":\"oceng1\"}'"
missing "a rule of fw4" 'H=$(nft -a list chain inet fw4 input | sed -n "s/.*oc-office.*handle //p"); nft delete rule inet fw4 input handle $H'
want "the third is whole" 'complete: true' "$(r "$P inspect 3" 2>/dev/null)"
echo "== a check while another engineer's network hangs"
r 'mkdir -p /tmp/hangs; printf "#!/bin/sh\ncase \"\$*\" in *oceng4*) exec sleep 100000;; esac\nexec $(readlink -f $(which ip)) \"\$@\"\n" > /tmp/hangs/ip; chmod 755 /tmp/hangs/ip'
want "engineer 2" 'complete: true <nil> after [0-9]{1,3} ms' "$(r "$P beside 2 4" 2>/dev/null)"; r 'rm -r /tmp/hangs; killall sleep'
echo "== 31 engineers"
r "for s in \$(seq 1 31); do $P ensure \$s || echo failed; done" > /tmp/all 2>&1; want "31 networks" '^0$' "$(grep -c 'failed\|error' /tmp/all)"
T=$(r "$P inspect-all 31" 2>&1); want "asking for all of them" '^inspect-all [0-9]{1,3} ms' "$T"
want "the CPU for that" '.' "$(r "time $P inspect-all 31" 2>&1 | tr '\n' ' ')"
r "$P off"; want "nothing is left" '^0$' "$(r 'ip link | grep -c oceng; true')"
echo "DONE fails=$FAILS"
