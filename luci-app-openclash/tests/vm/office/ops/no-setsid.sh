# OpenWrt 22.03 and 23.05 have no setsid command. Without it too, a killed upgrade is taken back by itself
# (TXE-13744)
. "$OFF/router/helpers.sh"
proves healed
prepare() { hot_install "$PACKAGE" && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk; hot_helper /work/next.ipk /tmp/oc-hot.sh
   on_router 120 's=$(command -v setsid); mv "$s" /tmp/setsid.away; trap "mv /tmp/setsid.away $s" EXIT
      f=/usr/share/openclash/openclash_update.sh; was=$(ls -i $f)
      sh /tmp/oc-hot.sh /tmp/next.ipk > /tmp/o 2>&1 < /dev/null &
      while [ "$(ls -i $f 2>/dev/null)" = "$was" ]; do kill -0 $! 2>/dev/null || { cat /tmp/o; echo "it ended before it replaced anything"; exit 1; }; done
      kill -9 $(pgrep -f "^sh /tmp/oc-hot.sh /tmp/next.ipk") $(pidof opkg); [ -f /etc/openclash.keep/started ] || { echo "not in the middle of an install"; exit 1; }
      i=0; while [ -e /etc/openclash.keep ] && [ $i -lt 60 ]; do sleep 1; i=$((i + 1)); done
      [ ! -e /etc/openclash.keep ] || { echo "nothing has put the version from before back after $i s"; exit 1; }'
   healed "$PACKAGE"
}
