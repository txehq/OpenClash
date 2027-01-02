# the whole network restarted beside two engineers: their networks are gone until they are made again, and nothing leaves
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"
proves restarted gone
known_net_restart 4
allow_replaced "oc-office-dhcp/*" "each engineer's DHCP server belongs to their interface"
for s in 1 2; do allow "interface oceng$s: removed: ifindex=<n>" "it is made again"; allow "interface oceng$s: added: ifindex=<n>" "it is made again"; done
for s in 1 2; do engineer_notices $s "their network is gone until it is made again"; done
prepare() { engineers_up; }
op() {
   net_restart
   prove gone vm "! ip link show type vlan | grep oceng && pidof clash | grep -q ' ' && echo 'no interface of an engineer, while the cores run'"
   engineers_nets 1 2; nets_settled; engineers_ready
}
