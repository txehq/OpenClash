# a router where something already has a number that openclash-office wants, one conflict of each kind: its check names each,
# the networks that would be wrong are refused, and the router is left as it was
# needs the package as office.ipk in the state directory
. "$OFF/router/engineers.sh"
proves clean checked refused clean-again
prepare() { hot_install "$PACKAGE" && put_netctl && put_package /state/office.ipk /tmp/office.ipk && on_router 120 "opkg install /tmp/office.ipk" && vm "cat > /root/conflicts.sh" < "$OFF/router/conflicts.sh"; }
op() {
   prove clean on_router 30 "sh /root/conflicts.sh none"
   prove checked on_router 90 "sh /root/conflicts.sh check"
   prove refused on_router 90 "sh /root/conflicts.sh refuse"
   prove clean-again on_router 30 "sh /root/conflicts.sh none"
}
