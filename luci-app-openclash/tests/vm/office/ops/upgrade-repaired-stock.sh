# an install of stock OpenClash killed half-way, then run again to the end: upgrade-repaired without us
proves install-cut installed
allow_package_files
known_web_restart
known_nginx_files
known_dnsmasq_restart
op() { install_killed "$STOCK" opkg; opkg_install "$STOCK"; }
