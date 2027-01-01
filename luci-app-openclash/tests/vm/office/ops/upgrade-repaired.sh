# the upgrade killed half-way, then run again to the end
proves install-cut installed
allow_package_files
known_web_restart
known_watchdog_dns
known_all "TXE-13744 the repaired upgrade leaves instance 1 without boot links; stock keeps them" <<'E2'
file /etc/rc.d/K15openclash: gone (was: link:../init.d/openclash)
file /etc/rc.d/S99openclash: gone (was: link:../init.d/openclash)
E2
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { install_killed /work/next.ipk; hot_install /work/next.ipk; }
