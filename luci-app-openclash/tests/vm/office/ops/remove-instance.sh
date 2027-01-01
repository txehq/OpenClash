# the second instance stopped and removed: back to one catch-all
proves instance-removed
instance2_allow gone
known_dnsmasq_restart
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() { instance2_remove; }
