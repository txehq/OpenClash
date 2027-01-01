# the router's memory disk (/tmp) is full when stock OpenClash is installed again with opkg: tmp-full without us
allow_package_files
known_web_restart
known_nginx_files
why="TXE-13741 with /tmp full stock empties its profile and its core, and stays off"
known_clash_off "$why"
for p in "file /etc/openclash/config/office.yaml" "file /etc/openclash/*"; do known "$p" "$why"; done
ROUTER_TMP=/root
prepare() { put_package "$STOCK" /root/stock.ipk; }
op() {
   vm 'dd if=/dev/zero of=/tmp/fill bs=64k count=$(( ($(df -k /tmp | awk "NR==2 { print \$4 }") - 4096) / 64 )) 2>/dev/null; df -k /tmp'
   on_router 120 "opkg install --force-reinstall /root/stock.ipk"; echo "stock install with /tmp full: rc=$?"
   sleep 70
   vm "rm -f /tmp/fill; df -k /tmp; uptime"
}
