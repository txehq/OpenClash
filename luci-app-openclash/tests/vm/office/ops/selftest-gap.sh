# self-test: everything the router forwards or answers on the LAN is dropped for one second
want "gap *" "one second without traffic"
op() { on_router 20 'nft add table inet office_gap; nft "add chain inet office_gap c { type filter hook prerouting priority -500; }"; nft "add rule inet office_gap c iifname { br-lan, br-lan.20 } drop"; sleep 1; nft delete table inet office_gap'; }
