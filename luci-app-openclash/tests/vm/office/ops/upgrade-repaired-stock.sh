# an install of stock OpenClash killed half-way, then run again to the end: upgrade-repaired without us
allow_package_files
known_web_restart
known_nginx_files
known_dnsmasq_restart
why="TXE-13744 opkg stops the core, and it starts again; stock keeps its boot links"
known_clash_away "$why"
for p in "process openclash/*" "process openclash-watchdog/*" "dns * whoami.test A*"; do known "$p" "$why"; done
op() { hot_install_killed "$STOCK" opkg && on_router 300 "opkg install --force-reinstall /tmp/office-pkg.ipk"; }
