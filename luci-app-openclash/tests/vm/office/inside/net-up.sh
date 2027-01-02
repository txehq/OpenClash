#!/bin/bash
# The office's switch, clients and internet, inside the test container (TXE-13741):
#   ocbrA  a VLAN-aware bridge, the "switch": tap ocTapA to the router's eth0 (VLAN 1 untagged,
#          VLAN 20 tagged), clients "printer", "laptop" and "visitor" on VLAN 1, "lab" on VLAN 20
#   ocbrB  the router's unused eth2
#   lo     the addresses of world.py, and .193 as the source of connections to them
# Each client is a network namespace with one interface, addressed by DHCP (dhcp.sh). The
# container loses its default route: the VM and its clients can reach nothing outside.
set -euo pipefail
ip route del default 2>/dev/null || true
ip -6 route del default 2>/dev/null || true
for a in $(seq 161 191) 193 194 200 201 202 210 211 212 241; do ip addr replace 203.0.113.$a/32 dev lo; done
for a in 194 200 210 211 212 241; do ip route replace local 203.0.113.$a dev lo table local src 203.0.113.193; done
ip link show ocbrA >/dev/null 2>&1 || ip link add ocbrA type bridge vlan_filtering 1 vlan_default_pvid 1 mcast_snooping 0
ip link show ocbrB >/dev/null 2>&1 || ip link add ocbrB type bridge
for X in A B; do
   ip link show ocTap$X >/dev/null 2>&1 || ip tuntap add ocTap$X mode tap
   ip link set ocTap$X master ocbr$X up; ip link set ocbr$X up
done
bridge vlan add dev ocTapA vid 20
client() { # client <name> <mac> [vlan]
   ip netns list | grep -qw "$1" && return
   ip netns add "$1"
   ip link add "v-$1" type veth peer name eth0 address "$2" netns "$1"
   ip link set "v-$1" master ocbrA up
   if [ -n "${3:-}" ]; then bridge vlan del dev "v-$1" vid 1; bridge vlan add dev "v-$1" vid "$3" pvid untagged; fi
   ip -n "$1" link set lo up; ip -n "$1" link set eth0 up
}
client printer 02:00:5e:00:53:20
client laptop 02:00:5e:00:53:31
client lab 02:00:5e:00:53:42 20
# joins the network again and again (probes.py)
client visitor 02:00:5e:00:53:33
# OFFICE_ANNEX=1: a device that instance 2 serves (router/engineers.sh)
[ -z "${OFFICE_ANNEX:-}" ] || client annex 02:00:5e:00:53:34
# what the port forward from the internet leads to
pgrep -f "socat TCP-LISTEN:7007" >/dev/null || setsid ip netns exec printer socat TCP-LISTEN:7007,reuseaddr,fork PIPE > /dev/null 2>&1 < /dev/null &
# the laptop tags its frames with the first engineer's VLAN, which its port of the switch does not carry
if [ "${OFFICE_ENGINEERS:-0}" -gt 0 ] && ! ip -n laptop link show tag401 >/dev/null 2>&1; then
   ip -n laptop link add link eth0 name tag401 type vlan id 401; ip -n laptop link set tag401 up
fi
# OFFICE_ENGINEERS=<n>: and a device for each of n engineers, on VLAN 401 and up, which the switch carries
# to the router and to that device only
for s in $(seq 1 "${OFFICE_ENGINEERS:-0}"); do
   bridge vlan add dev ocTapA vid $((400 + s))
   client "eng$s" "$(printf '02:00:5e:00:54:%02x' "$s")" $((400 + s))
done
mkdir -p /run/office
echo "net-up done"
