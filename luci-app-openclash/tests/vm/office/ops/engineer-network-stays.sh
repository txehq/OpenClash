# an engineer's network made and opened, and left there (TXE-13749; needs netctl as engineer-network)
proves made
prepare() {
   [ -f /state/netctl ] || { echo "no netctl in the state directory (see ops/engineer-network.sh)"; return 1; }
   vm "cat > /tmp/netctl && chmod 755 /tmp/netctl" < /state/netctl
}
op() {
   on_router 60 "/tmp/netctl ensure 1 && /tmp/netctl open 1"
   prove made vm "/tmp/netctl inspect 1 && /tmp/netctl state 1 | grep 'access: open'"
}
