# the same upgrade, killed while opkg replaces the files, and not repaired
proves install-cut
allow_package_files
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { install_killed /work/next.ipk; }
