# an engineer's network made, opened, given another office service, blocked and deleted (TXE-13749)
# The office has to be exactly as before, so nothing is allowed. /state/netctl is the real network part
# of openclash-office: go build -o "$OCVM_DIR/netctl" ./tests/vm/netctl in office/.
proves made deleted
prepare() {
   [ -f /state/netctl ] || { echo "no netctl in the state directory (see ops/engineer-network.sh)"; return 1; }
   vm "cat > /tmp/netctl && chmod 755 /tmp/netctl" < /state/netctl
}
op() {
   on_router 60 "for i in 1 2; do /tmp/netctl ensure \$i && /tmp/netctl open \$i || exit 1; done; /tmp/netctl office 192.0.2.20 tcp 80"
   prove made vm "/tmp/netctl inspect 1 && /tmp/netctl inspect 2 && /tmp/netctl state 1 | grep 'access: open' && ip -br addr show oceng1 | grep 10.40.1.1/24"
   sleep 3
   on_router 60 "/tmp/netctl office 192.0.2.20 tcp 443; /tmp/netctl portal 1 && /tmp/netctl open 1 && /tmp/netctl block 1 && /tmp/netctl remove 1 && sleep 2 && /tmp/netctl inspect 2 | grep true && /tmp/netctl remove 2"
   prove deleted vm "! ip link show oceng1 2>/dev/null && ! ip link show oceng2 2>/dev/null && ! nft list table inet oc_office 2>/dev/null && ! ls /usr/share/nftables.d/chain-pre/*/zz-oc-office.nft 2>/dev/null && echo 'no interface, table or file is left'"
}
