# installed, second instance added and removed, back to stock: everything must be as it was
allow_package_files
known_web_restart
known_nginx_files
known_dnsmasq_restart
known "operation status" "TXE-13741 stock replaces the cache.db that the running core holds open"
known "process openclash_2-watchdog/*: new: not running" "TXE-13741 procd keeps an empty entry of the removed instance"
op() {
   hot_install "$PACKAGE" && instance2_add &&
   on_router 120 "/etc/init.d/openclash_2 stop; sh /usr/share/openclash/openclash_instance.sh remove 2" &&
   put_package "$STOCK" /tmp/stock.ipk && on_router 300 "sh /tmp/oc-hot.sh /tmp/stock.ipk"
}
