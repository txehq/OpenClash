#!/bin/sh
# killer.sh <n>: on the router, for ../ops/killed-anywhere.sh. Runs the hot install of /tmp/next.ipk
# and /tmp/this.ipk in turn, kills each run (the helper, opkg and every script opkg started) at the
# next of n evenly spread moments, runs it again to the end, and compares with the state before.
N=$1
HOT=/tmp/oc-hot.sh
state() {
   # every setting, every file of the user, the links of the boot and the running cores
   (cd /etc && find config openclash openclash_2 -type f ! -name 'cache.db*' ! -path '*/history/*' -exec sha256sum {} + | sort -k 2
      ls -l rc.d | awk '/openclash/ { print $9, $10, $11 }'
      for p in $(pidof openclash_watchdog.sh); do sed 's/^.*) //' "/proc/$p/stat" 2>/dev/null | grep '^T' > /dev/null && echo "a watchdog is paused"; done
      echo "opkg knows: $(grep -c '^Package:' /usr/lib/opkg/status)"
      ls -id openclash/cache.db openclash_2/cache.db
      echo "cores: $(pidof clash | tr ' ' '\n' | sort | tr '\n' ' ')"
      ls -d /etc/openclash.keep* /tmp/openclash.bak /tmp/openclash /tmp/openclash_instances.bak 2>/dev/null)
}
# every process of the session that the helper leads
kill_session() {
   local p s
   for s in /proc/[0-9]*/stat; do
      p=$(sed 's/^.*) //' "$s" 2>/dev/null | awk '{ print $4 }')
      [ "$p" = "$1" ] && { s=${s%/stat}; kill -9 "${s#/proc/}" 2>/dev/null; }
   done
}
ms() { awk '{ print int($1 * 1000) }' /proc/uptime; }
phase() {
   if [ ! -f /etc/openclash.keep/complete ]; then echo "before the settings were kept, or after the end"
   elif [ ! -f /usr/lib/opkg/info/luci-app-openclash.list ]; then echo "opkg had removed the old version"
   elif [ ! -f /etc/init.d/openclash ] || [ ! -f /etc/config/openclash ]; then echo "files were missing"
   elif [ -f /etc/uci-defaults/luci-openclash ]; then echo "in uci-defaults, or before it"
   else echo "settings kept, files in place"; fi
}
tar -xzOf /tmp/this.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > $HOT
state > /tmp/killer.want
t0=$(ms); sh $HOT /tmp/next.ipk > /tmp/killer.log 2>&1 || { cat /tmp/killer.log; echo "the upgrade itself failed"; exit 1; }
took=$(($(ms) - t0))
echo "one upgrade takes $took ms"
bad=0 i=0 cut=0
while [ "$i" -lt "$N" ]; do
   i=$((i + 1))
   ipk=/tmp/this.ipk; [ $((i % 2)) = 0 ] && ipk=/tmp/next.ipk
   at=$((took * i / (N + 1)))
   t0=$(ms)
   setsid sh $HOT $ipk > /tmp/killer.log 2>&1 < /dev/null &
   pid=$!
   # this busybox sleeps whole seconds only
   while [ "$(ms)" -lt $((t0 + at)) ]; do :; done
   sid=$(sed 's/^.*) //' "/proc/$pid/stat" 2>/dev/null | awk '{ print $4 }')
   if [ "$sid" = "$pid" ]; then
      kill_session "$sid"; kill_session "$sid"; cut=$((cut + 1)); was=$(phase)
   else was="it had ended"; fi
   wait "$pid" 2>/dev/null
   command rm -f /var/lock/opkg.lock
   sh $HOT $ipk > /tmp/killer.log 2>&1; rc=$?
   state > /tmp/killer.have
   if [ "$rc" = 0 ] && cmp -s /tmp/killer.want /tmp/killer.have; then echo "ok   kill $i at $at ms: $was"
   else
      bad=$((bad + 1)); echo "BAD  kill $i at $at ms: $was; run again: rc=$rc"; tail -n 3 /tmp/killer.log
      awk 'NR == FNR { a[$0] = 1; next } !($0 in a) { print "  now: " $0 }' /tmp/killer.want /tmp/killer.have | head -n 8
      awk 'NR == FNR { a[$0] = 1; next } !($0 in a) { print "  was: " $0 }' /tmp/killer.have /tmp/killer.want | head -n 8
   fi
done
echo "killed $cut of $N runs, $bad ended differently"
[ "$bad" = 0 ] && [ "$cut" -ge $((N * 2 / 3)) ]
