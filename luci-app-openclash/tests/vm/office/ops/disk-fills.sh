# the disk fills up while opkg writes our package: the install must fail and put the settings back,
# and the same install must succeed once there is space (TXE-13744)
allow_package_files
allow "file /etc/nginx/conf.d/openclash.*: new: *" "the first install over stock adds the dashboard to nginx"
for c in firewall openclash; do allow "config $c.*office_note*" "what the user changes after the failed install"; done
op() {
   put_package "$PACKAGE" /tmp/office-pkg.ipk
   vm "tar -xzOf /tmp/office-pkg.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh"
   on_router 200 'sums() { (cd /etc && sha256sum config/* openclash/custom/* openclash/overwrite/* openclash/config/*; ls rc.d | grep openclash; pidof clash; ls -i openclash/cache.db); }
      sums > /tmp/was; pkgs=$(grep -c "^Package:" /usr/lib/opkg/status)
      # from the moment the old files go, something else writes as fast as it can
      (while [ -f /usr/share/openclash/openclash_update.sh ]; do :; done; dd if=/dev/zero of=/fill bs=64k; while [ ! -f /tmp/filled ]; do dd if=/dev/zero bs=4k >> /fill; done) > /dev/null 2>&1 &
      sh /tmp/oc-hot.sh /tmp/office-pkg.ipk; rc=$?
      df -k / | tail -n 1
      sums > /tmp/now
      touch /tmp/filled; wait; rm -f /fill
      echo "install while the disk filled up: rc=$rc"
      [ "$rc" != 0 ] || { echo "it reported success"; exit 1; }
      cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; exit 1; }
      # opkg writes its list of packages into the live file
      n=$(grep -c "^Package:" /usr/lib/opkg/status); echo "packages that opkg knows: $n, before: $pkgs"; [ "$n" = "$pkgs" ] || exit 1
      # the installed version is back, whole, and nothing waits for the next boot
      opkg status luci-app-openclash | grep "^Version: 0.48.002$" || exit 1
      for f in $(grep -v "^/etc/uci-defaults/" /usr/lib/opkg/info/luci-app-openclash.list); do [ -e "$f" ] || { echo "missing: $f"; exit 1; }; done
      ls -d /etc/openclash.keep* /etc/uci-defaults/*openclash* 2>/dev/null && { echo "left over"; exit 1; }
      # what the user changes now may not be taken back: not by the next boot, and not by the next install
      sleep 2
      uci set firewall.office_note=rule; uci set firewall.office_note.enabled=0; uci commit firewall
      uci set openclash.config.office_note=1; uci commit openclash
      kept() { [ "$(uci -q get openclash.config.office_note)$(uci -q get firewall.office_note.enabled)" = 10 ] || { echo "$1 took back what the user changed"; exit 1; }; }
      sh /tmp/oc-hot.sh --boot || exit 1
      kept "the next boot"
      sh /tmp/oc-hot.sh /tmp/office-pkg.ipk || exit 1
      kept "the next install"'
}
