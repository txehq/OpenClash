# 31 engineers at work, then all of it turned off and every core removed: the office notices nothing
# needs OC_VM_MEM=4096 OC_VM_CPUS=4
DEVICES=31
. "$OFF/router/engineers.sh"
proves installed engineers off
known_nginx_files
allow_package_files
for s in $(seq 1 31); do known "process openclash_$((10 + s))-watchdog/openclash_$((10 + s))-watchdog: new: not running" "TXE-13741 procd keeps an empty entry of the removed instance"; done
op() {
   engineers_up
   prove engineers vm "$NETCTL state 31"
   sleep 30
   on_router 120 "$NETCTL off"
   prove off vm "! ip link show type vlan | grep oceng && ! nft list table inet oc_office 2>/dev/null && ! nft list table inet oc_office_limits 2>/dev/null && echo 'no interface or table is left'"
   engineers_gone 1 31
   on_router 20 "rm $NETCTL /etc/config/openclash_instances"; table_as_before
}
