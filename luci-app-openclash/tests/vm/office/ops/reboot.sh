# a reboot of the router with our package and a second instance
allow_reboot
known_instance2_boot
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() { reboot_router && { core_ready 2 40; true; }; }
