# the router's disk is full when stock OpenClash is installed again with opkg: disk-full without us
# It empties Clash's profile, and Clash is off afterwards: always a failure (../first-run.md)
proves disk-full installed disk-freed
allow_package_files
known_web_restart 2 1 20
known_nginx_files
op() { fill_disk / /fill 0; opkg_install "$STOCK"; sleep 70; free_disk / /fill; }
