# plain opkg install --force-reinstall, and opkg alone is killed just as the package's postrm begins: that looks for
# a running opkg to tell a reinstall from a removal. The settings have to come back (TXE-13765)
. "$OFF/router/helpers.sh"
proves put-back same-rules
allow_package_files; rules_moved
known_plain one
prepare() { hot_install "$PACKAGE"; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   put_package "$PACKAGE" /tmp/this.ipk; rules_keep
   on_router 120 'p=/usr/lib/opkg/info/luci-app-openclash.postrm; cp -p $p /tmp/postrm
      sh /tmp/office-sums.sh > /tmp/was
      sed -i "1a killall -9 opkg; echo reached > /tmp/postrm.killed; while pidof opkg >/dev/null; do :; done" $p
      opkg install --force-reinstall /tmp/this.ipk > /tmp/o 2>&1 < /dev/null; echo "opkg: $?"
      [ -f /tmp/postrm.killed ] || { echo "the postrm never ran"; cat /tmp/o; exit 1; }
      i=0; while { [ -e /etc/openclash.keep ] || pidof sh | grep -q " .* .* "; } && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done
      [ ! -f $p ] || cp -p /tmp/postrm $p
      sh /tmp/office-sums.sh > /tmp/now; cmp /tmp/was /tmp/now || { echo "gone: $(grep -vxFf /tmp/now /tmp/was | wc -l) of $(wc -l < /tmp/was) lines; the kept copy: $(ls -d /etc/openclash.keep 2>&1)"; exit 1; }
      echo "opkg killed as the postrm began; after $i s all $(wc -l < /tmp/was) lines are as before" > /tmp/office-evidence'
   prove put-back evidence
   core_ready 1; rules_same
}
