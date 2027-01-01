# the router's memory disk (/tmp) is nearly full when our package is installed over stock
allow_package_files
ROUTER_TMP=/root
why="TXE-13741 the installer backs up into the full /tmp and puts the damaged copy back: the settings are reset"
for p in "config openclash.config.lan_ac_black_ips: gone*" "config openclash.*" "file /etc/openclash/*"; do known "$p" "$why"; done
# 4 of 14 runs; stock 0 of 11
why="TXE-13741 with /tmp full the kernel panics, because procd dies, and the router restarts without Clash"
for p in "process *" "gap *" "broken *" "operation status"; do sometimes "$p" "$why"; done
for p in "dns * whoami.test A*" "dns answers to the probe *" "exit *" "clash openclash *" "listener *: gone (was: clash)" "nft inet fw4 chain *: *penclash*" \
   "nft inet fw4 chain *: *OpenClash*" "nft inet fw4 chain openclash*" "nft inet fw4 set china_ip_route*: gone*" "nft inet fw4 set lan_ac_*: gone*" "nft inet fw4 set localnetwork: gone*" \
   "policy-rule IPv4 priority 999: gone*" "route IPv4 table 354 *" "config dhcp.@dnsmasq[0].*" \
   "file /etc/nginx/conf.d/openclash.*: new: *" "file /etc/uci-defaults/luci-openclash: new: *"; do sometimes "$p" "$why"; done
prepare() { put_package "$PACKAGE" /root/office-pkg.ipk; }
op() {
   vm "tar -xzOf /root/office-pkg.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /root/oc-hot.sh"
   vm 'dd if=/dev/zero of=/tmp/fill bs=64k count=$(( ($(df -k /tmp | awk "NR==2 { print \$4 }") - 4096) / 64 )) 2>/dev/null; df -k /tmp'
   on_router 120 "sh /root/oc-hot.sh /root/office-pkg.ipk"; echo "hot install with /tmp full: rc=$?"
   sleep 70
   vm "rm -f /tmp/fill; df -k /tmp; uptime"
}
