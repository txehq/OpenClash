#!/bin/sh
# odd-states.sh: on the router, for ../ops/odd-states.sh: states that a cut-off install can leave, and what the
# helper makes of them. /tmp has next.ipk and oc-hot.sh
fail() { echo "$*"; exit 1; }
# the helper and its guard are killed: --check ends the recovery and wakes the watchdogs
state() { sed 's/^.*) //' "/proc/$1/stat" | cut -c1; }
w=$(pidof openclash_watchdog.sh | awk '{ print $1 }'); [ -n "$w" ] || fail "no watchdog"
setsid sh /tmp/oc-hot.sh /tmp/next.ipk > /tmp/o 2>&1 < /dev/null &
while [ ! -f /etc/openclash.keep/started ] || [ "$(state "$w")" != T ]; do kill -0 $! 2>/dev/null || { cat /tmp/o; fail "no moment to kill it"; }; done
kill -9 $(pgrep -f "sh .* --guard") $(pgrep -f "^sh /tmp/oc-hot.sh"); killall -9 opkg 2>/dev/null
sleep 1; [ "$(state "$w")" = T ] || fail "the watchdog was not paused: nothing to test"
sh /tmp/oc-hot.sh --check /tmp/next.ipk || fail "--check says no"
[ "$(state "$w")" != T ] && [ ! -e /etc/openclash.keep ] || fail "the watchdog is still paused, or something is left"
echo "--check after a kill: recovered, and the watchdog runs again"

# functions of the helper, each alone
for f in settings_ok edited legacy_stale whole; do sed -n "/^$f() {.*}\$/p;/^$f() {\$/,/^}/p" /tmp/oc-hot.sh; done > /tmp/functions.sh
CONF=/etc/config/openclash LEGACY=/tmp/legacy INFO=/usr/lib/opkg/info PKG=luci-app-openclash HOME_DIR=/etc/openclash UI=/usr/share/openclash/ui DEFAULTS=/etc/uci-defaults/luci-openclash SUMS=/tmp/files.md5
. /tmp/functions.sh
cp /usr/share/openclash/files.md5 $SUMS; whole || fail "a whole package is called cut off"
for n in 0 1 60 $(($(wc -l < $SUMS) - 1)); do
   head -n "$n" /usr/share/openclash/files.md5 > $SUMS
   ! whole || fail "a list of checksums with $n lines passes as whole"
done
echo "a cut-off list of checksums is noticed"

at() { touch -d "$(date -d "@$(($(date +%s) + $1))" "+%Y-%m-%d %H:%M:%S")" "$2"; }
list=/etc/openclash/custom/openclash_custom_rules.list
mkdir -p $LEGACY; : > $LEGACY/complete; at 60 $LEGACY/complete
cp -p $CONF /tmp/conf; cp -p $list /tmp/list
! legacy_stale || fail "unchanged settings are called newer"
at 3600 $list; legacy_stale || fail "a list that was changed an hour later is not noticed"
cp /usr/share/openclash/res/default.uci $CONF; at 3600 $CONF
! legacy_stale || fail "the package's own settings are taken for the user's"
rm $CONF; ! legacy_stale || fail "no settings are taken for the user's"
cp -p /tmp/conf $CONF; cp -p /tmp/list $list
echo "the copy of an unfinished upgrade is called old only when the user has changed something since"

# the scripts of stock and v0.48.002_p1 let uci cut the router's settings off on a full disk, and uci can
# still read them
sed -n '/^config_ok() {$/,/^}/p' /tmp/oc-hot.sh > /tmp/functions.sh; . /tmp/functions.sh
KEEP=/tmp/keep; mkdir -p $KEEP/etc; cp -p /etc/config/dhcp /tmp/dhcp
{ cat /tmp/dhcp; i=0; while [ "$i" -lt 150 ]; do i=$((i + 1)); printf "\nconfig host\n\toption name 'office-%03d'\n" "$i"; done; } > $KEEP/etc/dhcp
cat $KEEP/etc/dhcp > /etc/config/dhcp; config_ok dhcp || whole=no
head -c 4096 $KEEP/etc/dhcp > /etc/config/dhcp; reads=no; uci -q show dhcp >/dev/null && reads=yes; config_ok dhcp && cut=passes
cp -p /tmp/dhcp /etc/config/dhcp; rm -r $KEEP
[ -z "$whole" ] || fail "whole settings of the router are called damaged"
[ -z "$cut" ] || fail "cut-off settings of the router pass as whole (uci reads them: $reads)"
echo "cut-off settings of the router are noticed (uci reads them: $reads)"
echo "5 odd states: recovered by --check, cut-off checksums, the package's own settings, a changed list, cut-off settings of the router" > /tmp/office-evidence
