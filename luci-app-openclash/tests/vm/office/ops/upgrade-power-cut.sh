# the upgrade cut off by a power failure half-way, then the router boots
allow_package_files; allow_reboot
known_instance2_boot
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { hot_install_killed /work/next.ipk power && boot "$IMG" && { office_ready 240; core_ready 1 30; true; }; }
