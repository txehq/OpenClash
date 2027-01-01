# the upgrade cut off by a power failure half-way, then the router boots
proves install-cut rebooted
allow_package_files; allow_reboot
known_after_start 30
known_instance2_boot   # of the release that is installed: its boot script is what runs
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { install_power_cut /work/next.ipk; }
