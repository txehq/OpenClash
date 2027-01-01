# the upgrade killed at 30 moments, from its first second to its last, and run again each time: the
# settings, the boot links and the running cores must be the same after every one (TXE-13744)
allow_package_files
prepare() {
   hot_install "$PACKAGE" && instance2_add && next_version "$PACKAGE" /work/next.ipk &&
   put_package /work/next.ipk /tmp/next.ipk && put_package "$PACKAGE" /tmp/this.ipk
}
op() { vm "cat > /tmp/office-killer.sh" < "$OFF/router/killer.sh" && on_router 900 "sh /tmp/office-killer.sh ${KILLS:-30}"; }
