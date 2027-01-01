# back to stock OpenClash 0.48.002 with plain opkg
allow_package_files
known_web_restart
known_dnsmasq_restart
why="TXE-13741 plain opkg stops the core, and it starts again"
known_clash_away "$why"
for p in "process openclash/*" "process openclash-watchdog/*" "dns * whoami.test A*"; do
   known "$p" "$why"
done
prepare() { hot_install "$PACKAGE"; }
op() { put_package "$STOCK" /tmp/stock.ipk; on_router 300 "opkg install --force-downgrade /tmp/stock.ipk"; }
