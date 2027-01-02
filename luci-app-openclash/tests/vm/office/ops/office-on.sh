# openclash-office installed, turned on with nobody set up, turned off and removed: its daemon comes and goes, and that is all
# needs the package as office.ipk in the state directory
proves on off office-removed
prepare() { hot_install "$PACKAGE" && put_package /state/office.ipk /tmp/office.ipk; }
op() {
   on_router 120 "opkg install /tmp/office.ipk && uci set oc-office.office.enabled=1 && uci commit oc-office && /etc/init.d/oc-office restart; sleep 40"
   prove on vm "pgrep oc-officed && oc-office preflight | head -c 60"
   on_router 60 "uci set oc-office.office.enabled=0; uci commit oc-office; /etc/init.d/oc-office restart; sleep 20"
   prove off vm "! pgrep oc-officed && ! nft list tables | grep oc_office && echo 'no daemon and no table'"
   on_router 120 "opkg remove openclash-office; rm /tmp/office.ipk"
   prove office-removed vm "! opkg status openclash-office | grep '^Status: install' && echo 'not installed'"
}
