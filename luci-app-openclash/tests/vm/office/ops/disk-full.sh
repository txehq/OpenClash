# the router's disk is full when our package is installed over stock; the space is freed
# after 70 s, so that OpenClash's watchdog (every 60 s) has met the full disk too
proves disk-full installed disk-freed
allow_package_files
op() { fill_disk / /fill 0; hot_install "$PACKAGE"; sleep 70; free_disk / /fill; }
