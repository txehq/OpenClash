#!/bin/sh
# killer.sh <n> [recovery]: on the router, for ../ops/killed-anywhere.sh and recovery-killed.sh. Runs the hot
# install of /tmp/next.ipk and /tmp/this.ipk in turn and kills each run (the helper, opkg and every script
# opkg started) at the next of n moments: a third while it checks and copies, the others after that. After every second kill nobody does anything: the
# helper's guard must put the installed version back by itself. In the others the guard is killed too, and
# the install is run again at once. Each time everything is compared with the state before.
# recovery: the kills are at the moments when opkg replaces files, and then the recovery is killed too, at
# the next of n moments: the guard, and after it the boot's. The boot after that must end it
N=$1 MODE=${2:-install}
HOT=/tmp/oc-hot.sh
INFO=/usr/lib/opkg/info/luci-app-openclash
KEEP=/etc/openclash.keep
HOOK=/etc/uci-defaults/00_openclash_keep
version() { opkg status luci-app-openclash | sed -n 's/^Version: //p'; }
state() {
   # every setting, every file of the user, the links of the boot, the running cores, and nothing left over
   (cd /etc && find config openclash openclash_2 -type f ! -name 'cache.db*' ! -path '*/history/*' -exec sha256sum {} + | sort -k 2
      ls -l rc.d | awk '/openclash/ { print $9, $10, $11 }'
      for p in $(pidof openclash_watchdog.sh); do sed 's/^.*) //' "/proc/$p/stat" 2>/dev/null | grep '^T' > /dev/null && echo "a watchdog is paused"; done
      echo "opkg knows: $(grep -c '^Package:' /usr/lib/opkg/status)"
      ls -id openclash/cache.db openclash_2/cache.db
      echo "cores: $(pidof clash | tr ' ' '\n' | sort | tr '\n' ' ')"
      ls -d /etc/openclash.* /etc/uci-defaults/*openclash* /tmp/openclash.bak /tmp/openclash /tmp/openclash_instances.bak) 2>/dev/null
   # the package: whole, and its files, opkg's files and opkg's list of one and the same version
   ls /usr/lib/opkg/info | grep '^luci-app-openclash\.'
   (cd / && md5sum -c /usr/share/openclash/files.md5 2>/dev/null) | grep -v ': OK$'
   # not the dashboards: the user's replace the package's. opkg writes its list in any order
   grep -v '^/etc/uci-defaults/\|^/usr/share/openclash/ui/' $INFO.list | sort | while read -r f; do [ -e "$f" ] || echo "missing: $f"; done
   [ "$(version)" = "$(sed -n 's/^Version: //p' $INFO.control)" ] || echo "opkg's list and control file disagree"
   [ "$(version | grep -c '_p99$')" = "$(grep -c '^# payload p99$' /usr/share/openclash/openclash_geo.sh)" ] || echo "files of another version than $(version)"
   grep -l 'replaced by openclash_hot_install' $INFO.*
}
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
# this busybox sleeps whole seconds only
until_ms() { while [ "$(ms)" -lt "$1" ]; do :; done; }
phase() {
   if [ -f $KEEP/rolling_back ]; then echo "rolling back"
   elif [ ! -f $KEEP/complete ]; then echo "before the settings were kept, or after the end"
   elif [ ! -f $KEEP/started ]; then echo "kept, before opkg"
   elif [ ! -f $INFO.list ]; then echo "opkg had removed the old version"
   elif [ ! -f /etc/init.d/openclash ] || [ ! -f /etc/config/openclash ]; then echo "files were missing"
   elif [ -f /etc/uci-defaults/luci-openclash ]; then echo "in uci-defaults, or before it"
   else echo "files in place"; fi
}
compare() { # <what>: with the state before
   state > /tmp/killer.have
   cmp -s /tmp/killer.want /tmp/killer.have && return 0
   echo "  $1:"
   awk 'NR == FNR { a[$0] = 1; next } !($0 in a) { print "  now: " $0 }' /tmp/killer.want /tmp/killer.have | head -n 8
   awk 'NR == FNR { a[$0] = 1; next } !($0 in a) { print "  was: " $0 }' /tmp/killer.have /tmp/killer.want | head -n 8
   return 1
}
other() { if [ "$(version | grep -c _p99)" = 0 ]; then echo /tmp/next.ipk; else echo /tmp/this.ipk; fi; }
tar -xzOf /tmp/this.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > $HOT
state > /tmp/killer.want
# when the copy in $KEEP is complete: what comes after it is the shorter part, and the one that matters
t0=$(ms); sh $HOT /tmp/next.ipk > /tmp/killer.log 2>&1 &
pid=$!; while [ ! -f $KEEP/complete ] && kill -0 $pid 2>/dev/null; do :; done; kept=$(($(ms) - t0))
wait $pid || { cat /tmp/killer.log; echo "the upgrade itself failed"; exit 1; }
took=$(($(ms) - t0 - kept)) early=$((N / 3))
echo "one upgrade takes $((kept + took)) ms, $took of them after the settings are kept"
compare "after a complete upgrade" || exit 1
bad=0 i=0 cut=0 alone=0 both=0 again=0
while [ "$i" -lt "$N" ]; do
   i=$((i + 1)) ok=1 was=""
   ipk=$(other)
   setsid sh $HOT "$ipk" > /tmp/killer.log 2>&1 < /dev/null &
   pid=$!
   if [ "$MODE" = recovery ]; then
      f=$(ls -i /etc/init.d/openclash)
      while [ "$(ls -i /etc/init.d/openclash 2>/dev/null)" = "$f" ] && kill -0 $pid 2>/dev/null; do :; done
      until_ms $(($(ms) + i * 37 % 300))
   elif [ "$i" -le "$early" ]; then until_ms $(($(ms) + kept * i / (early + 1)))
   else
      while [ ! -f $KEEP/complete ] && kill -0 $pid 2>/dev/null; do :; done
      until_ms $(($(ms) + took * (i - early - 1) / (N - early)))
   fi
   sid=$(sed 's/^.*) //' "/proc/$pid/stat" 2>/dev/null | awk '{ print $4 }')
   if [ "$sid" = "$pid" ]; then
      [ "$MODE$((i % 2))" = install1 ] && g=$(guards) && kill -9 $g 2>/dev/null && both=$((both + 1))
      kill_session "$sid"; kill_session "$sid"; cut=$((cut + 1)); was=$(phase)
      [ "$MODE$((i % 2))" = install1 ] && kill -9 $(guards) 2>/dev/null
   else was="it had ended"; fi
   wait "$pid" 2>/dev/null
   if [ "$MODE" = recovery ] && [ "$sid" = "$pid" ]; then
      # the guard, as soon as it has begun, then the boot, each a little later than the last time
      # (versions without these marks: it begins within a second)
      s=$(($(ms) + 2500)); [ -f $KEEP/started ] || [ -f $KEEP/mark.started ] || s=$(($(ms) + 300)); while [ -f $KEEP/complete ] && [ ! -f $KEEP/rolling_back ] && [ "$(ms)" -lt "$s" ]; do :; done
      # with everything the guard has started, as a power cut does: an rm of its own beside that of the boot
      # leaves empty directories
      until_ms $(($(ms) + i * 1500 / N)); for g in $(guards); do kill_session "$g"; done; kill -9 $(guards) 2>/dev/null; was="$was; guard killed: $(phase)"
      [ -f $KEEP/complete ] && again=$((again + 1))
      if [ -f $HOOK ]; then
         setsid sh -c "( . $HOOK ) && rm -f $HOOK" > /dev/null 2>&1 < /dev/null &
         pid=$!; until_ms $(($(ms) + 50 + (N - i) * 1500 / N)); kill_session $pid; kill_session $pid; wait $pid 2>/dev/null
         was="$was; boot killed: $(phase)"
         [ ! -f $KEEP/complete ] || [ -f $HOOK ] || { ok=0; echo "  the hook is gone, and the recovery has not ended"; }
         [ ! -f $HOOK ] || { ( . $HOOK ) > /tmp/killer.log 2>&1 && rm -f $HOOK || { ok=0; echo "  the last boot failed"; cat /tmp/killer.log; }; }
      fi
      # a boot starts the watchdogs anew
      killall -CONT openclash_watchdog.sh 2>/dev/null
      compare "after the last boot" || ok=0
   elif [ "$MODE$((i % 2))" = install0 ] && [ "$sid" = "$pid" ]; then
      s=0; while [ -n "$(guards)" ] && [ "$s" -lt 60 ]; do sleep 1; s=$((s + 1)); done
      was="$was; the guard took $s s, $(version)"
      compare "left alone" || ok=0
      alone=$((alone + 1))
   fi
   if [ "$MODE" = install ]; then
      # where the killed one was already complete, this is the way back
      sh $HOT "$(if [ $((i % 2)) = 0 ]; then other; else echo "$ipk"; fi)" > /tmp/killer.log 2>&1 || { ok=0; echo "  run again: rc not 0"; tail -n 3 /tmp/killer.log; }
      compare "run again" || ok=0
   fi
   if [ "$ok" = 1 ]; then echo "ok   kill $i: $was"; else bad=$((bad + 1)); echo "BAD  kill $i: $was"; fi
done
if [ "$MODE" = recovery ]; then
   end="killed $cut of $N runs and then the recovery, $again of them before its end, $bad ended differently"; echo "$end"
   [ "$bad" = 0 ] && [ "$again" -ge $((N / 3)) ] || exit 1
else
   end="killed $cut of $N runs, $alone of them left alone, $both with the guard, $bad ended differently"; echo "$end"
   [ "$bad" = 0 ] && [ "$both" -ge $((N / 4)) ] && [ "$cut" -ge $((N * 2 / 3)) ] || exit 1
fi
echo "$end" > /tmp/office-evidence
