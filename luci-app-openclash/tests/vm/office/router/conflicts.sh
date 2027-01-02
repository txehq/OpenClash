# conflicts.sh none|check|refuse: on the router, for ../ops/conflicts.sh (TXE-13765). Each conflict is made, asked about and
# taken away again. What would hurt the office is only shown to the check: a file in the place of the bridge's
# own, and a setting that is never committed.
said() { oc-office preflight --offline | tr '{' '\n' | grep '"code":"\(clash\|capacity\|config\|foreign\|live_read_failed\)"' | grep -v '"note":true\|"field":"issuer"'; }
none() { ! said || { echo "a problem without a conflict"; exit 1; }; }
n=0
# has <what> <message> <make> <undo>: the check names it, and after the undo it is silent again
has() {
   sh -c "$3" || { echo "$1: could not be made"; exit 1; }
   got=$(said); sh -c "$4" || { echo "$1: could not be undone"; exit 1; }
   echo "$got" | grep -q "$2" || { echo "$1: not named, it said: $got"; exit 1; }
   left=$(said); [ -z "$left" ] || { echo "$1: still there after the undo: $left"; exit 1; }
   n=$((n + 1)); names="$names $1,"
}
# refuses <what> <message> <make> <undo>: the network itself is refused, and nothing of it is left
refuses() {
   sh -c "$3" || { echo "$1: could not be made"; exit 1; }
   got=$(/root/netctl ensure 1 2>&1); rc=$?
   left=$(ip link show oceng1 2>/dev/null; nft list tables | grep oc_office; ip rule | grep '0x4[0-9a-f]*001')
   sh -c "$4" || { echo "$1: could not be undone"; exit 1; }
   [ "$rc" != 0 ] && echo "$got" | grep -q "$2" || { echo "$1: not refused (rc=$rc): $got"; /root/netctl off; exit 1; }
   [ "$5" = theirs ] || [ -z "$left" ] || { echo "$1: refused, but this is left: $left"; /root/netctl off; exit 1; }
   n=$((n + 1)); names="$names $1,"
}
case "$1" in
none) none; echo "the check names nothing" ;;
check)
   has VLAN "VLAN 405 is used by" "ip link add link br-lan name tst405 type vlan id 405" "ip link del tst405"
   has "route in any table" "10.40.2.0/24 overlaps 10.40.2.0/25" "ip route add 10.40.2.0/25 dev br-lan.20 table 77" "ip route del 10.40.2.0/25 dev br-lan.20 table 77"
   has address "10.40.3.0/24 overlaps 10.40.3.0/24" "ip addr add 10.40.3.9/24 dev docker0" "ip addr del 10.40.3.9/24 dev docker0"
   has port "port 20020 is used by a running program" "uhttpd -p 127.0.0.1:20020 -h /www; sleep 1" "kill \$(netstat -lntp | sed -n 's#.*:20020 .* \([0-9]*\)/.*#\1#p'); sleep 1"
   has "mark in a policy rule" "mark 0x4002 is used by a policy rule" "ip rule add fwmark 0x4002 lookup 77" "ip rule del fwmark 0x4002 lookup 77"
   has "mark in the firewall" "mark 0x4002 is used by a firewall rule" "nft 'add table inet octest; add chain inet octest c; add rule inet octest c meta mark set 0x4002'" "nft delete table inet octest"
   has "route table" "route table 16390 is used by" "ip route add 192.0.2.250/32 dev br-lan table 16390" "ip route del 192.0.2.250/32 dev br-lan table 16390"
   has "fake-IP range" "fake-IP pools of /21 are needed" "ip route add 198.19.8.0/21 dev br-lan.20 table 77" "ip route del 198.19.8.0/21 dev br-lan.20 table 77"
   has "instance number" "OpenClash instance 15 already exists" "cp /etc/config/openclash /etc/config/openclash_15" "rm /etc/config/openclash_15"
   has "interface name" "the interface oceng4 exists and was not made by the office network" "ip link add link br-lan name oceng4 type vlan id 3000" "ip link del oceng4"
   echo "$n conflicts named:${names%,}" ;;
refuse)
   f=/sys/class/net/br-lan/bridge/vlan_filtering
   refuses "a LAN bridge that filters VLANs" "filters VLANs" "echo 1 > /tmp/one; mount --bind /tmp/one $f" "umount $f; rm /tmp/one; grep -qx 0 $f"
   refuses "auto_includes 0" "auto_includes is 0" "cp /etc/config/firewall /tmp/fw; sed -i \"/^config defaults/a\\\\	option auto_includes '0'\" /tmp/fw; mount --bind /tmp/fw /etc/config/firewall" "umount /etc/config/firewall; rm /tmp/fw"
   refuses "a policy rule that decides before ours" "before" "ip rule add pref 350 from 10.40.0.0/16 lookup main" "ip rule del pref 350"
   refuses "a VLAN in use" "VLAN 401 on br-lan is already used" "ip link add link br-lan name tst401 type vlan id 401" "ip link del tst401"
   refuses "an interface of that name" "oceng1" "ip link add link br-lan name oceng1 type vlan id 3000" "ip link del oceng1" theirs
   refuses "a firewall table of that name" "oc_office" "nft 'add table inet oc_office; add chain inet oc_office c'" "nft delete table inet oc_office" theirs
   echo "$n networks refused:${names%,}" ;;
esac
