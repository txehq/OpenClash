# openclash-office, turned on, upgraded to the next version: its daemon starts again, the settings stay, and nobody else notices
# needs the package as office.ipk in the state directory
proves upgraded
allow_replaced "oc-office/*" "the daemon is the new one"
allow "package openclash-office" "the package itself"
allow "config oc-office-opkg.*: new: *" "opkg keeps the settings that were changed, and puts the new version's own beside them"
# the next version: the same package with a higher number
next_office() {
   local t; t=$(mktemp -d)
   mkdir "$t/p" "$t/c" && tar -xzf "$1" -C "$t/p" && tar -xzpf "$t/p/control.tar.gz" -C "$t/c" && sed -i 's/^Version: .*/Version: 9.9.9-r1/' "$t/c/control" &&
   tar --owner=0 --group=0 -czf "$t/p/control.tar.gz" -C "$t/c" . && tar --owner=0 --group=0 -czf "$2" -C "$t/p" . && rm -rf "$t"
}
prepare() {
   hot_install "$PACKAGE" && put_package /state/office.ipk /tmp/office.ipk && next_office /state/office.ipk /work/next.ipk && put_package /work/next.ipk /tmp/next.ipk &&
   on_router 120 "opkg install /tmp/office.ipk && uci set oc-office.office.enabled=1 && uci commit oc-office && /etc/init.d/oc-office restart; sleep 10; pgrep oc-officed"
}
op() {
   local was; was=$(vm "pgrep oc-officed"); [ -n "$was" ]
   on_router 120 "opkg install /tmp/next.ipk; sleep 20"
   prove upgraded vm "now=\$(pgrep oc-officed) && [ \"\$now\" != \"$was\" ] && [ \"\$(uci get oc-office.office.enabled)\" = 1 ] && opkg status openclash-office | grep '^Version: 9.9.9'"
}
