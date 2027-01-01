# back to stock OpenClash 0.48.002 with plain opkg
proves installed
allow_package_files
known_web_restart 1 1 15
known_dnsmasq_restart
known_clash_away "TXE-13741 plain opkg stops the core, and it starts again" 13 22
prepare() { hot_install "$PACKAGE"; }
op() { opkg_install "$STOCK" --force-downgrade; }
