# a WireGuard VPN that goes down and connects again, beside two engineers: they do not get into it, and the DNS server that
# has a route of its own because of it is refused to their cores. firewall4 makes its rules anew with every network that comes up
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"; . "$OFF/router/wireguard.sh"
proves down up refused
known_fw 9
known_rule_moves
allow "interface wg0: removed: ifindex=<n>" "the VPN is made anew"; allow "interface wg0: added: ifindex=<n>" "the VPN is made anew"
allow "listener udp *: new: ?" "WireGuard takes another port"; allow "listener udp *: gone (was: ?)" "WireGuard takes another port"
prepare() { wg_up && engineers_up && wg_works; }
op() {
   on_router 60 "ifdown wg0; sleep 5"
   prove down vm "! ip link show wg0 2>/dev/null && echo 'no interface wg0'"
   on_router 60 "ifup wg0; sleep 8"; wg_works
   prove up vm "wg show wg0 latest-handshakes | cut -f 2"
   on_router 30 "$NETCTL ensure 1"
   prove refused vm "ip route show table all match 203.0.113.211 | grep '^203.0.113.211 '"
   ! core_way 1 203.0.113.211 | grep 'dev eth1'
   core_way 1 203.0.113.210 | grep 'dev eth1'
   engineers_ready
}
