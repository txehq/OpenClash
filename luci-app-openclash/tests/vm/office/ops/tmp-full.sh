# the router's memory disk (/tmp) is nearly full when our package is installed over stock: refused, and
# nothing changes; with the space back it installs
. "$OFF/router/helpers.sh"
proves disk-full refused disk-freed installed
allow_package_files
known_nginx_files
ROUTER_TMP=/root
op() { fill_disk /tmp /tmp/fill 4096; hot_refused "$PACKAGE" "not enough space in /tmp"; sleep 70; free_disk /tmp /tmp/fill; hot_install "$PACKAGE"; }
