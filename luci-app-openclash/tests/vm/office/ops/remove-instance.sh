# the second instance stopped and removed: back to one catch-all
instance2_allow
known_dnsmasq_restart
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() { on_router 120 "/etc/init.d/openclash_2 stop; sh /usr/share/openclash/openclash_instance.sh remove 2"; }
