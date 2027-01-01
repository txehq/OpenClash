# the router's disk is full when stock OpenClash is installed again with opkg: disk-full without us
allow_package_files
known_web_restart
known_nginx_files
why="TXE-13744 stock keeps the settings on a full disk, but empties the profile and stays off"
known_clash_off "$why"
for p in "file /etc/openclash/config/office.yaml" "file /etc/openclash/*"; do known "$p" "$why"; done
op() {
   put_package "$STOCK" /tmp/stock.ipk
   on_router 120 'dd if=/dev/zero of=/fill bs=64k >/dev/null 2>&1; df -k /'
   on_router 300 "opkg install --force-reinstall /tmp/stock.ipk"; echo "stock install on a full disk: rc=$?"
   sleep 70
   vm "rm -f /fill; df -k /"
}
