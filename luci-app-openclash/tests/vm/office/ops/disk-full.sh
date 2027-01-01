# the router's disk is full when our package is installed over stock: refused, and nothing changes, also
# 70 s later, when OpenClash's watchdog (every 60 s) has met the full disk; with the space back it installs
. "$OFF/router/helpers.sh"
proves disk-full refused disk-freed installed
allow_package_files
known_nginx_files
op() { fill_disk / /fill 0; hot_refused "$PACKAGE" "not enough space on the disk"; sleep 70; free_disk / /fill; hot_install "$PACKAGE"; }
