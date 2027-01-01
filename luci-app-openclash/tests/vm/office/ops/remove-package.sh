# our package removed with opkg. It takes the catch-all with it, as stock's removal does
# (remove-package-stock), so the clients behind Clash lose DNS and their exit: that is reported
allow_openclash_gone
why="TXE-13741 removing OpenClash takes the catch-all with it, as in stock"
known_clash_away "$why"
for p in "dns * whoami.test A*" "exit *" "process dnsmasq/*" "process nginx/instance1 workers" "broken http to nginx" \
   "file /etc/nginx/conf.d/openclash.*: gone*"; do
   known "$p" "$why"
done
prepare() { hot_install "$PACKAGE"; }
op() { on_router 120 "opkg remove luci-app-openclash"; }
