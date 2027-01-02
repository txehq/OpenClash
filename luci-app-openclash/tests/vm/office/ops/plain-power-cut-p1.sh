# the power fails while plain opkg replaces the released v0.48.002_p1, two instances, whose postrm has deleted
# all settings: they are still on the disk, and one run of the helper after the boot brings all back (TXE-13744)
. "$OFF/router/helpers.sh"
proves install-cut installed same rebooted
allow_package_files; allow_reboot
known_away 1 20 20 90   # from the moment opkg stops the core until OpenClash is started after the boot
known_after_start 30
known "gap a device that joins: <3-20> s without an answer, from <0-400> s" "TXE-13741 stopping instance 1 restarts dnsmasq, with stock too" 0-8
# the same two minutes: the last start here is that after the boot and the helper, at up to 110 s
for l in "gap new connections through Clash: <0.5-3> s without an answer, from <141-230> s" \
   "broken new connections through Clash: <1-200>x from <141-230> s to <141-230> s: [Errno 101] Network is unreachable"; do
   known "$l" "TXE-13741 after Clash started again some new connections fail for a moment, with stock too" 0-5
done
ROUTER_TMP=/root
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   local was from cut="" i
   vm "cat > /root/office-sums.sh" < "$OFF/router/sums.sh"
   put_package /work/next.ipk /root/next.ipk; hot_helper /work/next.ipk /root/oc-next.sh
   on_router 60 'sh /root/office-sums.sh settings > /root/was; sync'
   was=$(boot_id)
   # the old postrm has deleted the settings, and the new files are on their way
   vm "cat > /root/cut.sh" <<'E2'
setsid opkg install /root/next.ipk > /root/cut.out 2>&1 < /dev/null &
while [ -f /etc/config/openclash ] || [ -f /usr/share/openclash/openclash_update.sh ]; do :; done
echo "the settings are deleted; on the disk: $(ls -d /etc/openclash.* 2>/dev/null)" > /tmp/office-cut
E2
   vm "{ setsid sh /root/cut.sh > /dev/null 2>&1 < /dev/null & }"
   for i in $(seq 1 600); do cut=$(vm "cat /tmp/office-cut 2>/dev/null" 2>/dev/null) && [ -n "$cut" ] && break; sleep 0.1; done
   [ -n "$cut" ] || { echo "opkg never got there"; return 1; }
   from=$(mono)
   sleep "${CUT_AFTER:-0}"
   kill -9 "$(cat "$IMG.pid")"; sleep 1; rm -f "$IMG.pid"
   proven install-cut "$cut; power cut"
   boot "$IMG"
   install_with /work/next.ipk on_router 120 'echo "after the boot: $(ls -d /etc/config/openclash /etc/openclash.legacy /etc/init.d/openclash 2>/dev/null | tr "\n" " ")"; ls -la --full-time /etc/uci-defaults /etc/openclash.legacy /etc/openclash.legacy/* /etc/config/openclash* 2>&1; date; sh /root/oc-next.sh /root/next.ipk'
   on_router 60 'sh /root/office-sums.sh settings > /root/now
      cmp /root/was /root/now || { grep -vxFf /root/was /root/now; echo ---; grep -vxFf /root/now /root/was; exit 1; }
      ls -d /etc/openclash.legacy /etc/openclash.keep /etc/uci-defaults/*openclash* 2>/dev/null && { echo "left over"; exit 1; }
      echo "all $(wc -l < /root/was) settings, files and boot links are back" > /root/office-evidence'
   prove same evidence
   on_router 200 '/etc/init.d/openclash restart; /etc/init.d/openclash_2 restart'
   core_ready 2
   router_back "$was" "$from"
}
