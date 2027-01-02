# the second engineer deleted with all of theirs, and the slot given to somebody else
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves deleted made
engineer_notices 2 "they are deleted, and the next one is set up"
for p in "openclash_12/*" "openclash_12-watchdog/*" "oc-office-dhcp/oceng2"; do allow_replaced "$p" "the next one's"; done
allow "interface oceng2: *" "the next one's"
# every instance gets new passwords, and an id of its own
allow "config openclash_12.*" "the next one's"
allow "file /etc/openclash_12/*" "the next one's"
allow "clash openclash_12 *" "the next one's"
prepare() { engineers_up; }
op() {
   on_router 30 "$NETCTL block 2 && $NETCTL remove 2"
   engineers_gone 2 2
   prove deleted vm "! ip link show oceng2 2>/dev/null && ! nft list table inet oc_office | grep oceng2 && ! uci -q show openclash_12 && echo 'no interface, rule or core of slot 2 is left'"
   engineers_cores 2 2; engineers_nets 2 2; nets_settled
   prove made core_of 12
   engineers_ready
}
