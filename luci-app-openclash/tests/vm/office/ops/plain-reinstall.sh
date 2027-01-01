# plain opkg install --force-reinstall, which removes the package with all settings and installs it again, two
# instances: killed after the removal, it puts all back by itself; repeated, it ends with the same settings.
# Refused when the disk is too full for the copy (TXE-13744)
. "$OFF/router/helpers.sh"
proves refused put-back installed same same-rules
allow_package_files; rules_moved
known_plain two 3 110
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   put_package "$PACKAGE" /tmp/this.ipk; rules_keep
   on_router 120 'sh /tmp/office-sums.sh > /tmp/was
      n=$(($(df -kP /etc | awk "END { print \$(NF-2) }") - 16384)); dd if=/dev/zero of=/fill bs=1k count=$n 2>/dev/null
      rc=0; opkg install --force-reinstall /tmp/this.ipk > /tmp/o 2>&1 || rc=$?; cat /tmp/o; rm /fill
      # opkg itself notes the removal before it asks the package
      sleep 3; sh /tmp/office-sums.sh | sed "s/^Status: deinstall /Status: install /" > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      grep -q "not enough space on the disk" /tmp/o || exit 1
      echo "rc=$rc, $(grep "not enough space" /tmp/o | cut -c1-120)" > /tmp/office-evidence'
   prove refused evidence
   # the pauses keep the three interruptions apart in the record
   core_ready 1; core_ready 2; sleep 5
   on_router 200 'conf=/etc/config/openclash
      setsid opkg install --force-reinstall /tmp/this.ipk > /tmp/o 2>&1 < /dev/null &
      while [ -f $conf ] && [ -n "$(pidof opkg)" ]; do :; done
      killall -9 opkg; [ ! -f $conf ] || { echo "the settings were never away"; cat /tmp/o; exit 1; }
      i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done
      sh /tmp/office-sums.sh > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      echo "killed with the settings deleted; after $i s all $(wc -l < /tmp/was) lines are as before" > /tmp/office-evidence'
   prove put-back evidence
   core_ready 1; core_ready 2; sleep 5
   install_with "$PACKAGE" on_router 300 "opkg install --force-reinstall /tmp/this.ipk"
   on_router 120 'i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; sleep 2
      sh /tmp/office-sums.sh > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      echo "all $(wc -l < /tmp/was) lines are as before" > /tmp/office-evidence'
   prove same evidence
   core_ready 1; core_ready 2; rules_same
}
