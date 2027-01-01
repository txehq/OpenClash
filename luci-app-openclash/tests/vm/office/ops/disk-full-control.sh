# the router's disk is full for 80 s and then freed, nothing is installed: the control of disk-full
op() {
   on_router 120 'dd if=/dev/zero of=/fill bs=64k >/dev/null 2>&1; df -k /; sleep 80; rm -f /fill; df -k /'
}
