# an install of stock OpenClash killed half-way, then run again to the end: upgrade-repaired without us
proves install-cut installed
allow_package_files
known_web_restart "<2-3>" 1 20
known_nginx_files
known_dnsmasq_restart
known_clash_away "TXE-13744 opkg stops the core, and it starts again; stock keeps its boot links" 15 28
op() { install_killed "$STOCK" opkg; opkg_install "$STOCK"; }
