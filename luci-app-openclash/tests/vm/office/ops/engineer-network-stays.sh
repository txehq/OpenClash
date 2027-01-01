# an engineer's network made and opened, and left there (TXE-13749; needs netctl as engineer-network)
proves made
for p in "address oceng1" "interface oceng1" "listener tcp 10.40.1.1:5453" "listener udp 10.40.1.1:5453" "nft table inet oc_office" "nft inet oc_office *" "nft table inet oc_office_limits" "nft inet oc_office_limits *" \
   "policy-rule IPv4 priority 401" "policy-rule IPv4 priority 402" "policy-rule IPv4 priority 403" \
   "policy-rule IPv4 priority 404" "policy-rule IPv4 priority 405" "policy-rule IPv4 priority 406" "process oc-office-dhcp/oceng1" "route IPv4 table 16385 *" \
   "route IPv4 table local 10.40.1.* dev oceng1" "route IPv4 table main 10.40.1.0/24 dev oceng1" "sysctl net.ipv*.oceng1.*"; do
   allow "$p: new: *" "the engineer's own network"
done
allow "nft inet fw4 chain *: added: *ifname \"oceng*\" meta mark 0x00024000 accept comment \"oc-office: passed by table inet oc_office\"" "what our table passed, firewall4 accepts"
prepare() {
   [ -f /state/netctl ] || { echo "no netctl in the state directory (see ops/engineer-network.sh)"; return 1; }
   vm "cat > /tmp/netctl && chmod 755 /tmp/netctl" < /state/netctl
}
op() {
   on_router 60 "/tmp/netctl ensure 1 && /tmp/netctl open 1"
   prove made vm "/tmp/netctl inspect 1 && /tmp/netctl state 1 | grep 'access: open'"
}
