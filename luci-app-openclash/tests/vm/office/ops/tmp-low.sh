# 30 installs with /tmp as full as the installer accepts, and 30 with a little less room, which it
# refuses: the router must not restart (a full /tmp kills procd), and nothing may change (TXE-13744)
. "$OFF/router/helpers.sh"
proves no-restart
allow_package_files
known_nginx_files
servfail_known
ROUTER_TMP=/root
prepare() { put_package "$PACKAGE" /root/office-pkg.ipk && hot_helper "$PACKAGE" /root/oc-hot.sh; }
op() {
   on_router 600 'boot=$(cat /proc/sys/kernel/random/boot_id)
      left() { : > /tmp/fill; n=$(df -kP /tmp | awk "END { print \$4 }"); dd if=/dev/zero of=/tmp/fill bs=1k count=$((n - $1)) 2>/dev/null; }
      spare=$(sed -n "s/^TMP_SPARE=//p" /root/oc-hot.sh) ok=0 refused=0 i=0
      while [ "$i" -lt 30 ]; do
         i=$((i + 1))
         # the watchdog of OpenClash empties its log in /tmp when that has 1024 kB, which can be just now
         left $((spare - 1200)); sh /root/oc-hot.sh /root/office-pkg.ipk > /root/low.log 2>&1 || { grep -q "refused, nothing was changed: not enough space in /tmp" /root/low.log && refused=$((refused + 1)); }
         left $((spare + 256)); sh /root/oc-hot.sh /root/office-pkg.ipk > /root/low.log 2>&1 && ok=$((ok + 1)) || tail -n 3 /root/low.log
      done
      : > /tmp/fill
      echo "refused $refused of 30, installed $ok of 30"
      [ "$refused $ok" = "30 30" ] && [ "$(cat /proc/sys/kernel/random/boot_id)" = "$boot" ] || exit 1
      echo "refused $refused of 30, installed $ok of 30, still boot $boot" > /root/office-evidence'
   prove no-restart evidence
}
