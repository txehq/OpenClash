#!/bin/sh
# killer.sh <n>: on the router, for ../ops/killed-anywhere.sh. Runs the hot install of /tmp/next.ipk
# and /tmp/this.ipk in turn and kills each run (the helper, opkg and every script opkg started) at the
# next of n evenly spread moments. After every second kill nobody does anything: the helper's guard must
# put the installed version back by itself. In the others the guard is killed too, and the install is
# run again at once. Each time everything is compared with the state before.
N=$1
HOT=/tmp/oc-hot.sh
LIST=/usr/lib/opkg/info/luci-app-openclash.list
state() {
   # every setting, every file of the user and of the package (the two packages differ only in their
   # version), the links of the boot, the running cores, and nothing left over
   (cd /etc && find config openclash openclash_2 -type f ! -name 'cache.db*' ! -path '*/history/*' -exec sha256sum {} + | sort -k 2
      grep -v '^/etc/openclash/\|^/etc/config/\|^/etc/uci-defaults/' $LIST | sort | tr '\n' '\0' | xargs -0 md5sum
      ls /usr/lib/opkg/info | grep '^luci-app-openclash\.'
      ls -l rc.d | awk '/openclash/ { print $9, $10, $11 }'
      for p in $(pidof openclash_watchdog.sh); do sed 's/^.*) //' "/proc/$p/stat" 2>/dev/null | grep '^T' > /dev/null && echo "a watchdog is paused"; done
      echo "opkg knows: $(grep -c '^Package:' /usr/lib/opkg/status)"
      ls -id openclash/cache.db openclash_2/cache.db
      echo "cores: $(pidof clash | tr ' ' '\n' | sort | tr '\n' ' ')"
      ls -d /etc/openclash.keep* /etc/uci-defaults/*openclash* /tmp/openclash.bak /tmp/openclash /tmp/openclash_instances.bak) 2>/dev/null
}
version() { opkg status luci-app-openclash | sed -n 's/^Version: //p'; }
# every process of the session that the helper leads
kill_session() {
   local p s
   for s in /proc/[0-9]*/stat; do
      p=$(sed 's/^.*) //' "$s" 2>/dev/null | awk '{ print $4 }')
      [ "$p" = "$1" ] && { s=${s%/stat}; kill -9 "${s#/proc/}" 2>/dev/null; }
   done
}
guards() { pgrep -f 'sh .* --guard'; } # there is no pkill here
ms() { awk '{ print int($1 * 1000) }' /proc/uptime; }
phase() {
   if [ ! -f /etc/openclash.keep/complete ]; then echo "before the settings were kept, or after the end"
   elif [ ! -f $LIST ]; then echo "opkg had removed the old version"
   elif [ ! -f /etc/init.d/openclash ] || [ ! -f /etc/config/openclash ]; then echo "files were missing"
   elif [ -f /etc/uci-defaults/luci-openclash ]; then echo "in uci-defaults, or before it"
   else echo "settings kept, files in place"; fi
}
compare() { # <what>: with the state before
   state > /tmp/killer.have
   cmp -s /tmp/killer.want /tmp/killer.have && return 0
   echo "  $1:"
   awk 'NR == FNR { a[$0] = 1; next } !($0 in a) { print "  now: " $0 }' /tmp/killer.want /tmp/killer.have | head -n 8
   awk 'NR == FNR { a[$0] = 1; next } !($0 in a) { print "  was: " $0 }' /tmp/killer.have /tmp/killer.want | head -n 8
   return 1
}
tar -xzOf /tmp/this.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > $HOT
state > /tmp/killer.want
t0=$(ms); sh $HOT /tmp/next.ipk > /tmp/killer.log 2>&1 || { cat /tmp/killer.log; echo "the upgrade itself failed"; exit 1; }
took=$(($(ms) - t0))
echo "one upgrade takes $took ms"
compare "after a complete upgrade" || exit 1
bad=0 i=0 cut=0 alone=0 both=0
while [ "$i" -lt "$N" ]; do
   i=$((i + 1)) ok=1
   ipk=/tmp/this.ipk; [ "$(version | grep -c _p99)" = 0 ] && ipk=/tmp/next.ipk
   had=$(version)
   at=$((took * i / (N + 1)))
   t0=$(ms)
   setsid sh $HOT $ipk > /tmp/killer.log 2>&1 < /dev/null &
   pid=$!
   # this busybox sleeps whole seconds only
   while [ "$(ms)" -lt $((t0 + at)) ]; do :; done
   sid=$(sed 's/^.*) //' "/proc/$pid/stat" 2>/dev/null | awk '{ print $4 }')
   if [ "$sid" = "$pid" ]; then
      [ $((i % 2)) = 1 ] && g=$(guards) && kill -9 $g 2>/dev/null && both=$((both + 1))
      kill_session "$sid"; kill_session "$sid"; cut=$((cut + 1)); was=$(phase)
      [ $((i % 2)) = 1 ] && kill -9 $(guards) 2>/dev/null
   else was="it had ended"; fi
   wait "$pid" 2>/dev/null
   if [ $((i % 2)) = 0 ] && [ "$sid" = "$pid" ]; then
      s=0; while [ -n "$(guards)" ] && [ "$s" -lt 60 ]; do sleep 1; s=$((s + 1)); done
      was="$was; the guard took $s s, $(version)"
      compare "left alone" || ok=0
      alone=$((alone + 1))
      # killed at the very end, the new version may be complete
      [ "$(version)" = "$had" ] || ipk=/tmp/this.ipk
   fi
   sh $HOT $ipk > /tmp/killer.log 2>&1 || { ok=0; echo "  run again: rc not 0"; tail -n 3 /tmp/killer.log; }
   compare "run again" || ok=0
   if [ "$ok" = 1 ]; then echo "ok   kill $i at $at ms: $was"; else bad=$((bad + 1)); echo "BAD  kill $i at $at ms: $was"; fi
done
echo "killed $cut of $N runs, $alone of them left alone, $both with the guard, $bad ended differently"
[ "$bad" = 0 ] && [ "$both" -ge $((N / 4)) ] && [ "$cut" -ge $((N * 2 / 3)) ]
