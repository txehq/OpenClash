# the same upgrade, killed while opkg writes the files, and not repaired
allow_package_files
why="TXE-13741 half of the package is gone until the upgrade is run again"
for p in "config openclash.config.enable: gone*" "config openclash.config.lan_ac_black_ips: gone*" "config openclash.*" \
   "file /etc/openclash/*: gone*" "clash openclash *"; do
   known "$p" "$why"
done
sometimes "file /etc/init.d/openclash: gone*" "$why"   # depends on when it is killed
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { hot_install_killed /work/next.ipk; }
