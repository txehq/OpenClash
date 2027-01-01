# the router's disk is full when our package is installed over stock; the space is freed
# after 70 s, so that OpenClash's watchdog (every 60 s) has met the full disk too
allow_package_files
why="TXE-13744 an install on a full disk resets the settings, and the watchdog then empties /etc/config/dhcp"
for p in "config openclash.config.enable: '1' -> '0'" "config openclash.config.lan_ac_black_ips: gone*" "config openclash.*" \
   "config dhcp.@dnsmasq[0]: gone*" "config dhcp.*" "process dnsmasq/*" "dns laptop *.office.test A (dnsmasq)" "lease client *" \
   "listener *: gone (was: dnsmasq)" "clash openclash *" "file /etc/openclash/*" "file /etc/uci-defaults/luci-openclash: new: *"; do
   known "$p" "$why"
done
op() {
   on_router 120 'dd if=/dev/zero of=/fill bs=64k >/dev/null 2>&1; df -k /'
   hot_install "$PACKAGE"; echo "hot install on a full disk: rc=$?"
   sleep 70
   vm "rm -f /fill; df -k /"
}
