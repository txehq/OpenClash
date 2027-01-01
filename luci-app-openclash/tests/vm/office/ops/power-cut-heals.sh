# the same between two versions of our package, whose boot starts both instances: every setting and file, the
# boot links and what opkg knows are the same after the boot, and the kept copy is gone (TXE-13744)
. "$OFF/router/helpers.sh"
proves install-cut rebooted same
allow_reboot
known_after_start 30
ROUTER_TMP=/root
prepare() { hot_install "$PACKAGE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   vm "cat > /root/office-sums.sh" < "$OFF/router/sums.sh"
   on_router 60 'sh /root/office-sums.sh > /root/was; grep "^Version" /root/was'
   install_power_cut /work/next.ipk
   on_router 60 'sh /root/office-sums.sh > /root/now
      cmp /root/was /root/now || { grep -vxFf /root/was /root/now | head -n 20; echo ---; grep -vxFf /root/now /root/was | head -n 20; exit 1; }
      echo "the same $(wc -l < /root/was) lines after the boot" > /root/office-evidence; rm -f /root/was /root/now /root/office-sums.sh'
   prove same evidence
}
