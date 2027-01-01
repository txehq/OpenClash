#!/bin/sh
# status-cut.sh rebuilt|put-back: on the router, for ../ops/status-cut.sh: opkg's list of installed packages is
# cut short, and has to be whole again, with the same packages, versions, dependencies and settings files.
# /tmp has this.ipk (installed), next.ipk, note-1.ipk, note-2.ipk and oc-hot.sh
STATUS=/usr/lib/opkg/status
fail() { echo "$*"; exit 1; }
# a line for each package, without ours, whose version changes
entries() {
   awk -v RS= '{ v = ""; n = split($0, l, "\n")
      for (i = 1; i <= n; i++) { if (l[i] ~ /^(Package|Version|Depends|Provides|Architecture): /) v = v " | " l[i]; if (l[i] ~ /^ \//) { split(l[i], c, " "); v = v " " c[1] } }
      if ($2 != "luci-app-openclash") print v }' "$STATUS" | sort
}
same() { entries > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now | head -n 5; echo ---; grep -vxFf /tmp/now /tmp/was | head -n 5; exit 1; }; }
works() { opkg install --force-reinstall --noaction /tmp/this.ipk > /tmp/o 2>&1 || { cat /tmp/o; exit 1; }; }

if [ "$1" = rebuilt ]; then
   opkg install /tmp/note-1.ipk > /dev/null || fail "the test's own package"
   echo "changed by the user" > /etc/office_note
   entries > /tmp/was; cp "$STATUS" /tmp/whole; size=$(wc -c < "$STATUS") n=0 broken=0
   # between two entries, where the list looks whole
   note=$(awk '/^Package: office-note/ { print n; exit } { n += length($0) + 1 }' "$STATUS")
   for at in 0 1 $((size / 3)) $((size / 2 + 7)) "$note" $((size - 90)); do
      head -c "$at" /tmp/whole > "$STATUS"
      opkg install --force-reinstall --noaction /tmp/this.ipk > /tmp/o 2>&1 || broken=$((broken + 1))
      sh /tmp/oc-hot.sh /tmp/this.ipk > /tmp/o 2>&1 || { cat /tmp/o; exit 1; }
      echo "cut after $at of $size bytes: $(grep 'was cut off' /tmp/o | cut -c1-110)"
      same; works; n=$((n + 1))
   done
   # a package whose entry was made anew is upgraded: the user's settings stay
   opkg install /tmp/note-2.ipk > /tmp/o 2>&1 || { cat /tmp/o; exit 1; }
   opkg status office-note | grep -q '^Version: 2$' || fail "no upgrade"
   [ "$(cat /etc/office_note)" = "changed by the user" ] || fail "the upgrade overwrote settings: $(cat /etc/office_note)"
   opkg remove office-note > /dev/null; rm -f /etc/office_note /etc/office_note-opkg
   echo "cut at $n places (opkg itself refused at $broken): each time the same $(wc -l < /tmp/was) packages after the install; an upgrade keeps settings" > /tmp/office-evidence
   exit 0
fi

f=/usr/share/openclash/openclash_update.sh
at() { echo "$1 at $(cut -d' ' -f1 /proc/uptime) s"; }
db() { echo "$(grep -c '^Package: ' "$STATUS") $(tail -n 1 "$STATUS")"; }
entries > /tmp/was; whole=$(db) cut=0 n=0 busy=0
while [ "$n" -lt 20 ] && [ "$cut" -lt 5 ]; do
   n=$((n + 1)) inode=$(ls -i "$f")
   setsid sh /tmp/oc-hot.sh /tmp/next.ipk > /tmp/o 2>&1 < /dev/null &
   hot=$!
   while [ "$(ls -i "$f" 2>/dev/null)" = "$inode" ] && kill -0 "$hot" 2>/dev/null; do :; done
   if [ "$(ls -i "$f" 2>/dev/null)" = "$inode" ]; then
      # the guard of the last round may still hold the lock
      grep -q "another install is running" /tmp/o || { cat /tmp/o; fail "the install ended before it replaced anything"; }
      busy=$((busy + 1)); [ "$busy" -lt 10 ] || fail "another install is running, for ever"
      n=$((n - 1)); sleep 1; continue
   fi
   # opkg runs the package's setup, which ends with this file gone, and then writes its list: in short steps
   # from there, until the list is cut short
   while [ -e /etc/uci-defaults/luci-openclash ] && kill -0 "$hot" 2>/dev/null; do :; done
   # kill is built into the shell, a killall would take longer than opkg takes to write the list. The steps
   # grow, as opkg may not get to run in one that is too short
   p=$(pidof opkg) steps=0; kill -STOP $p 2>/dev/null
   while [ "$(db)" = "$whole" ] && kill -CONT $p 2>/dev/null; do
      steps=$((steps + 1)) j=0; while [ "$j" -lt $((2 + steps / 100)) ]; do j=$((j + 1)); done
      kill -STOP $p 2>/dev/null || break
   done
   now=$(db); [ -n "$(pidof opkg)" ] && [ "$now" != "$whole" ] && { cut=$((cut + 1)); echo "killed with ${now%% *} of ${whole%% *} packages in the list"; }
   kill -9 $(pgrep -f "^sh /tmp/oc-hot.sh /tmp/next.ipk") $(pidof opkg) 2>/dev/null
   at "round $n: killed after $steps steps"
   i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done
   at "recovered"
   [ "$(db)" = "$whole" ] || fail "now $(db), was $whole"
   same
   # a run that got to its end before the kill
   if opkg status luci-app-openclash | grep -q _p99; then sh /tmp/oc-hot.sh /tmp/this.ipk > /tmp/o 2>&1 || { cat /tmp/o; exit 1; }; fi
done
[ "$cut" -ge 3 ] || fail "only $cut kills of $n at that moment"
works
echo "killed $cut times while the list was cut short: whole again each time, by itself" > /tmp/office-evidence
