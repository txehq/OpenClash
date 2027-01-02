# openclash-office installed, turned off as it comes, left for a minute and removed: the router is as it was
# needs the package as office.ipk in the state directory
. "$OFF/router/helpers.sh"
proves office-installed office-removed
prepare() { hot_install "$PACKAGE" && put_package /state/office.ipk /tmp/office.ipk; }
op() {
   on_router 120 "opkg install /tmp/office.ipk"
   prove office-installed vm "opkg status openclash-office | grep '^Status: install user installed'; ! pgrep oc-officed"
   sleep 60
   on_router 120 "opkg remove openclash-office; rm /tmp/office.ipk"
   prove office-removed vm "! opkg status openclash-office | grep '^Status: install' && echo 'not installed'"
}
