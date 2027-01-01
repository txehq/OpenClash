# a second instance, for a range no client is in, added and started next to the catch-all
instance2_allow
known_dnsmasq_restart
prepare() { hot_install "$PACKAGE"; }
op() { instance2_add; }
