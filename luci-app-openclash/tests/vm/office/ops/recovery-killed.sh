# 24 installs killed while opkg replaces files, then the guard that puts the old version back is killed, then
# the boot that goes on with it: the boot after that must end it, with everything as before (TXE-13744)
. "$OFF/router/helpers.sh"
proves killed
allow_package_files
servfail_known
prepare() {
   hot_install "$PACKAGE" && instance2_add && next_payload "$PACKAGE" /work/next.ipk &&
   put_package /work/next.ipk /tmp/next.ipk && put_package "$PACKAGE" /tmp/this.ipk
}
op() {
   vm "cat > /tmp/office-killer.sh" < "$OFF/router/killer.sh"
   on_router 900 "sh /tmp/office-killer.sh ${KILLS:-24} recovery"
   prove killed evidence
}
