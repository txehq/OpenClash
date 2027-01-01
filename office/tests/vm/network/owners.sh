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
