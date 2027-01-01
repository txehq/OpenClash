# the hot install and its guard are both killed, and the settings are changed by hand before the next boot:
# the older copy must not overwrite them. Until then only root can read that copy (TXE-13744)
. "$OFF/router/helpers.sh"
proves newer-stay
allow "config openclash.config.office_note: *" "changed by hand, below"
prepare() { hot_install "$PACKAGE" && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk; hot_helper /work/next.ipk /tmp/oc-hot.sh
   on_router 120 'keep=/etc/openclash.keep hook=/etc/uci-defaults/00_openclash_keep
      setsid sh /tmp/oc-hot.sh /tmp/next.ipk > /tmp/stale.out 2>&1 < /dev/null &
      while [ ! -f $keep/complete ]; do :; done
      kill -9 $(pgrep -f "sh .* --guard"); kill -9 $(pgrep -f "sh /tmp/oc-hot.sh"); killall -9 opkg 2>/dev/null
      sleep 2
      [ -f $keep/complete ] && [ -f $hook ] || { echo "nothing was left to test with"; cat /tmp/stale.out; exit 1; }
      mode=$(ls -ld $keep | cut -c1-10); [ "$mode" = drwx------ ] || { echo "mode $mode"; exit 1; }
      uci set openclash.config.office_note=newer; uci commit openclash
      # as the boot does
      ( . $hook ) && rm -f $hook
      [ "$(uci get openclash.config.office_note)" = newer ] || { echo "the older settings are back"; exit 1; }
      ls -d $keep* $hook 2>/dev/null && { echo "left over"; exit 1; }
      grep -l "replaced by openclash_hot_install" /usr/lib/opkg/info/luci-app-openclash.* && exit 1
      killall -CONT openclash_watchdog.sh
      echo "the copy ($mode) is gone, and the setting changed after it is $(uci get openclash.config.office_note)" > /tmp/office-evidence'
   prove newer-stay evidence
}
