# the upgrade killed half-way, then run again to the end
proves install-cut installed
allow_package_files
known_web_restart
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { install_killed /work/next.ipk; hot_install /work/next.ipk; }
