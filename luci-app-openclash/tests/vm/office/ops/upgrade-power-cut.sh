# the upgrade cut off by a power failure half-way, then the router boots: that puts the release back, whole
. "$OFF/router/helpers.sh"
proves install-cut rebooted healed
allow_reboot
known_after_start 30
known_instance2_boot   # of the release that is installed: its boot script is what runs
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { install_power_cut /work/next.ipk; healed "$RELEASE"; }
