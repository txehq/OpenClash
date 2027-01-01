# during an install the package's default settings are in place for a moment: the watchdog, which would
# make Clash the router's DNS server by them, must be paused then, and run again after (TXE-13744)
. "$OFF/router/helpers.sh"
proves paused
allow_package_files
known_nginx_files
op() {
   put_package "$PACKAGE" /tmp/office-pkg.ipk; hot_helper "$PACKAGE" /tmp/oc-hot.sh
   on_router 120 'w=$(pidof openclash_watchdog.sh | awk "{ print \$1 }"); [ -n "$w" ] || { echo "no watchdog"; exit 1; }
      running() { case "$(sed "s/^.*) //" "/proc/$w/stat")" in T*) return 1 ;; esac; }
      (while [ ! -f /tmp/done ]; do
         grep -q "option enable_redirect_dns .1." /etc/config/openclash 2>/dev/null || continue
         if running; then echo awake; else echo paused; fi
      done) > /tmp/seen &
      rc=0; sh /tmp/oc-hot.sh /tmp/office-pkg.ipk || rc=$?
      touch /tmp/done; wait
      seen="default settings in place: $(grep -c paused /tmp/seen) times with the watchdog paused, $(grep -c awake /tmp/seen) times with it awake"; echo "$seen"
      running || { echo "the watchdog is still paused"; exit 1; }
      [ "$rc" = 0 ] && grep -q paused /tmp/seen && ! grep -q awake /tmp/seen || exit 1
      echo "$seen; it runs again" > /tmp/office-evidence'
   prove paused evidence
}
