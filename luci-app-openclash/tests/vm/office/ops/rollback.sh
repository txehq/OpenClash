# back to stock OpenClash 0.48.002 with plain opkg
proves installed
allow_package_files
known_web_restart
known_dnsmasq_restart
prepare() { hot_install "$PACKAGE"; }
op() { opkg_install "$STOCK" --force-downgrade; }
