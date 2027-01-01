# a reboot of the router with our package and a second instance
proves rebooted
allow_reboot
known_after_start 45
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() { reboot_router; }
