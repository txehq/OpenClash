# stock OpenClash removed with opkg: what a removal does without us
allow_openclash_gone
why="TXE-13741 removing OpenClash takes the catch-all with it, as in stock"
known_clash_away "$why"
for p in "dns * whoami.test A*" "exit *" "process dnsmasq/*" "process nginx/instance1 workers" "broken http to nginx"; do
   known "$p" "$why"
done
op() { on_router 120 "opkg remove luci-app-openclash"; }
