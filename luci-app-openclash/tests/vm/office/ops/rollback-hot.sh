# back to stock OpenClash 0.48.002 with our hot install helper
allow_package_files
known_web_restart
known "operation status" "TXE-13741 stock replaces the cache.db that the running core holds open"
prepare() { hot_install "$PACKAGE"; }
op() { put_package "$STOCK" /tmp/stock.ipk; on_router 300 "sh /tmp/oc-hot.sh /tmp/stock.ipk"; }
