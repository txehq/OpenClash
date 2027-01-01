# during an install the package's default settings are in place for a moment: the watchdog, which would
# make Clash the router's DNS server by them, must be paused then, and run again after (TXE-13744)
allow_package_files
allow "file /etc/nginx/conf.d/openclash.*: new: *" "the first install over stock adds the dashboard to nginx"
op() {
   put_package "$PACKAGE" /tmp/office-pkg.ipk
   on_router 120 'tar -xzOf /tmp/office-pkg.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh
      w=$(pidof openclash_watchdog.sh | awk "{ print \$1 }"); [ -n "$w" ] || { echo "no watchdog"; exit 1; }
      running() { case "$(sed "s/^.*) //" "/proc/$w/stat")" in T*) return 1 ;; esac; }
      (while [ ! -f /tmp/done ]; do
         grep -q "option enable_redirect_dns .1." /etc/config/openclash 2>/dev/null || continue
         if running; then echo awake; else echo paused; fi
      done) > /tmp/seen &
      sh /tmp/oc-hot.sh /tmp/office-pkg.ipk; rc=$?
      touch /tmp/done; wait
      echo "default settings in place: $(grep -c paused /tmp/seen) times with the watchdog paused, $(grep -c awake /tmp/seen) times with it awake"
      running || { echo "the watchdog is still paused"; exit 1; }
      [ "$rc" = 0 ] && grep -q paused /tmp/seen && ! grep -q awake /tmp/seen'
}
