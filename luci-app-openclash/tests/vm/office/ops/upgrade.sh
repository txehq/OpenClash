# the first release replaced by the next version of our package, two instances running
proves installed
allow_package_files
known_web_restart
known_watchdog_dns
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { hot_install /work/next.ipk; }
