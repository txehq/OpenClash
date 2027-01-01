# the router's memory disk (/tmp) is full when stock OpenClash is installed again with opkg: tmp-full without us
# It empties Clash's core and profile, and Clash is off afterwards: always a failure (../first-run.md)
proves disk-full installed disk-freed
allow_package_files
known_web_restart 2 1 20
known_nginx_files
ROUTER_TMP=/root
op() { fill_disk /tmp /tmp/fill 4096; opkg_install "$STOCK"; sleep 70; free_disk /tmp /tmp/fill; }
