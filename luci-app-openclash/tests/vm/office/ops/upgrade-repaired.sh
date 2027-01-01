# the upgrade killed half-way, then run again to the end
allow_package_files
known_web_restart
known "file /etc/rc.d/*openclash: gone*" "TXE-13744 the repeated upgrade leaves instance 1 disabled at boot"
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { hot_install_killed /work/next.ipk && hot_install /work/next.ipk; }
