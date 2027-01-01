# the upgrade killed at 30 moments, from its first second to its last, and half the time nobody runs it
# again: settings, files, boot links and running cores must be as before each time (TXE-13744)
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
   on_router 900 "sh /tmp/office-killer.sh ${KILLS:-30}"
   prove killed evidence
}
