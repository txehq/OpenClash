# wireguard.sh: a real VPN (TXE-13765), to a far end in the test container. The tunnel is 203.0.113.144/30, inside the
# range that OpenClash leaves alone here; the far end, .145, has an echo on port 7007. The router reaches it at 203.0.113.211,
# which is also a DNS server of its provider: netifd makes a route of its own to the far end of a tunnel, so no
# engineer's core may use that server any more. OpenClash takes what the router itself sends too, this tunnel included, so
# its far end is in OpenClash's list of addresses to leave alone, as a site with a VPN has to have it.
FAR=203.0.113.145
# wg_up: for "prepare", before anything else. netifd knows a new kind of network only after a start, so the router reboots
wg_up() {
   local far near f
   ip link add wgfar type wireguard && ip addr add $FAR/30 dev wgfar
   (umask 077; wg genkey > /work/far.key; wg genkey > /work/near.key)
   far=$(wg pubkey < /work/far.key) near=$(wg pubkey < /work/near.key)
   wg set wgfar listen-port 51820 private-key /work/far.key peer "$near" allowed-ips 203.0.113.146/32 && ip link set wgfar up
   setsid socat "TCP-LISTEN:7007,bind=$FAR,reuseaddr,fork" PIPE > /dev/null 2>&1 < /dev/null &
   vm "mkdir -p /tmp/wg"
   for f in $(awk '$2 ~ /\.ipk$/ { print $2 }' "$OFF/pins-wireguard"); do vm "cat > /tmp/wg/$f" < "/state/dl/$f" || return 1; done
   vm "cat > /tmp/wg/key" < /work/near.key
   on_router 90 "opkg install /tmp/wg/*.ipk || exit 1
      uci set network.wg0=interface; uci set network.wg0.proto=wireguard; uci set network.wg0.private_key=\"\$(cat /tmp/wg/key)\"; uci add_list network.wg0.addresses=203.0.113.146/30
      uci set network.wgpeer=wireguard_wg0; uci set network.wgpeer.public_key='$far'; uci set network.wgpeer.endpoint_host=203.0.113.211; uci set network.wgpeer.endpoint_port=51820
      uci set network.wgpeer.route_allowed_ips=1; uci set network.wgpeer.persistent_keepalive=5; uci add_list network.wgpeer.allowed_ips=203.0.113.144/30
      uci add firewall zone; uci set firewall.@zone[-1].name=wg; uci set firewall.@zone[-1].input=REJECT; uci set firewall.@zone[-1].output=ACCEPT; uci set firewall.@zone[-1].forward=REJECT
      uci set firewall.@zone[-1].masq=1; uci add_list firewall.@zone[-1].network=wg0
      for z in lan lab; do uci add firewall forwarding; uci set firewall.@forwarding[-1].src=\$z; uci set firewall.@forwarding[-1].dest=wg; done
      uci commit; rm -r /tmp/wg; echo 203.0.113.211/32 >> /etc/openclash/custom/openclash_custom_localnetwork_ipv4.list" &&
   reboot_router && wg_works
}
# wg_works: the laptop reaches the far end through the tunnel, and an engineer does not
wg_answers() { ip netns exec "$1" timeout 4 bash -c "exec 3<>/dev/tcp/$FAR/7007; echo the far end >&3; head -n 1 <&3" 2>/dev/null; }
wg_works() {
   local i; for i in $(seq 1 30); do [ "$(wg_answers laptop)" = "the far end" ] && break; sleep 1; done
   [ "$i" -lt 30 ] || { echo "nobody gets through the tunnel"; return 1; }
   [ "${ENGINEERS:-0}" = 0 ] || ! ip netns list | grep -qw eng1 || [ -z "$(wg_answers eng1)" ] || { echo "an engineer gets through the tunnel"; return 1; }
}
# of an engineer's core: may it go to this address? ("ip route get" with the mark the router gives to what a core sends)
core_way() { vm "ip route get $2 mark $((0x14000 + $1)) 2>&1"; }
