# the power fails while plain opkg replaces the released v0.48.002_p1, two instances, whose postrm has deleted
# all settings: they are still on the disk, and one run of the helper after the boot brings all back (TXE-13744)
. "$OFF/router/plain-allow.sh"
allow_package_files; allow_reboot
instance2_allow
plain_allow
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   vm "cat > /root/office-sums.sh" < "$OFF/router/sums.sh"
   put_package /work/next.ipk /root/next.ipk
   # not config/firewall: its bytes differ, its content does not. The office compares the content
   on_router 60 'sh /root/office-sums.sh | sed -n "/^[0-9a-f]\{64\} /p;/^[SK][0-9]/p" | grep -v " config/firewall$" > /root/was; cat /proc/sys/kernel/random/boot_id > /root/boot.was
      tar -xzOf /root/next.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /root/oc-hot.sh; grep -c . /root/was; sync' || return 1
   vm "cat > /root/cut.sh" <<'E2'
setsid opkg install /root/next.ipk > /root/cut.out 2>&1 < /dev/null &
i=0
# the old postrm has deleted the settings, and the new files are on their way
while [ -f /etc/config/openclash ] || [ -f /usr/share/openclash/openclash_update.sh ]; do :; done
echo "the settings are deleted; on the disk: $(ls -d /etc/openclash.* 2>/dev/null)" > /tmp/office-cut
E2
   vm "setsid sh /root/cut.sh > /dev/null 2>&1 < /dev/null &"
   for i in $(seq 1 600); do vm "[ -s /tmp/office-cut ]" 2>/dev/null && break; sleep 0.1; done
   vm "cat /tmp/office-cut"
   kill -9 "$(cat "$IMG.pid")"; echo "power cut"; sleep 1; rm -f "$IMG.pid"
   boot "$IMG" || return 1
   on_router 120 'cmp -s /root/boot.was /proc/sys/kernel/random/boot_id && { echo "it did not boot"; exit 1; }
      echo "after the boot: $(ls -d /etc/config/openclash /etc/openclash.legacy /etc/init.d/openclash 2>/dev/null | tr "\n" " ")"
      sh /root/oc-hot.sh /root/next.ipk || exit 1
      # config/.firewall.uci-XXXXXX: the copy that uci was writing when the power failed
      sh /root/office-sums.sh | sed -n "/^[0-9a-f]\{64\} /p;/^[SK][0-9]/p" | grep -v " config/firewall$\| config/\.[a-z]*\.uci-" > /root/now
      cmp /root/was /root/now || { grep -vxFf /root/was /root/now; echo ---; grep -vxFf /root/now /root/was; exit 1; }
      ls -d /etc/openclash.legacy /etc/openclash.keep /etc/uci-defaults/*openclash* 2>/dev/null && { echo "left over"; exit 1; }
      echo "all $(wc -l < /root/was) settings, files and boot links are back"
      for s in /etc/init.d/openclash /etc/init.d/openclash_2; do $s restart > /dev/null 2>&1 < /dev/null; done
      rm -f /root/was /root/now /root/boot.was /root/office-sums.sh /root/oc-hot.sh /root/cut.sh /root/cut.out /root/next.ipk' || return 1
   office_ready 240 && core_ready 1 && core_ready 2
}
