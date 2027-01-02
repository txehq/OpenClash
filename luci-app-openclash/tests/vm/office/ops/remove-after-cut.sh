# a reinstall with plain opkg is cut short together with its guard, and its copy and note stay. Then the package
# is removed: everything goes, as without them. The install after that finds the settings that the removal left in
# /tmp, and the router is as before (TXE-13744)
. "$OFF/router/helpers.sh"
proves cut all-gone installed same
allow_package_files; rules_moved
known_plain one 1 300
known_old_postrm 300   # as every removal
prepare() { hot_install "$PACKAGE"; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   put_package "$PACKAGE" /tmp/this.ipk
   on_router 200 'sh /tmp/office-sums.sh settings > /tmp/was
      setsid opkg install --force-reinstall /tmp/this.ipk > /tmp/o 2>&1 < /dev/null &
      while [ ! -f /etc/openclash.keep/started ]; do [ -n "$(pidof opkg)" ] || { cat /tmp/o; exit 1; }; done
      kill -9 $(pgrep -f "sh .* --guard"); killall -9 opkg; while pgrep -f "luci-app-openclash[.]p" > /dev/null; do sleep 1; done
      [ -f /etc/openclash.keep/plain ] && [ -f /etc/openclash.keep/complete ] || { echo "no note is left to test with"; ls /etc/openclash.keep; exit 1; }
      echo "the note and the copy of a cut reinstall are there" > /tmp/office-evidence'
   prove cut evidence
   on_router 120 'opkg remove luci-app-openclash || exit 1
      ls -d /etc/openclash* /etc/config/openclash* /etc/init.d/openclash* /etc/rc.d/*openclash* /etc/uci-defaults/*openclash* /usr/share/openclash /usr/lib/opkg/info/luci-app-openclash.* 2>/dev/null && { echo "left over"; exit 1; }
      uci -q get firewall.openclash && exit 1; opkg status luci-app-openclash | grep . && exit 1
      echo "nothing of it is left" > /tmp/office-evidence'
   prove all-gone evidence
   install_with "$PACKAGE" on_router 120 'opkg install /tmp/this.ipk || exit 1
      sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      echo "all $(wc -l < /tmp/was) settings are as before" > /tmp/office-evidence'
   prove same evidence
   core_ready 1
}
