# our package removed with opkg. It takes the catch-all with it, as stock's removal does
# (remove-package-stock): the clients behind Clash lose their DNS, so this run fails
proves removed
allow_openclash_gone
prepare() { hot_install "$PACKAGE"; }
op() { package_remove; }
