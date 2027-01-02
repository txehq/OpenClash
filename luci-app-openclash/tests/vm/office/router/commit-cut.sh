#!/bin/sh
# commit-cut.sh: on the router, for ../ops/commit-cut.sh. uci ignores write errors: on a full disk its commit
# renames a cut file into the place of the live one, which still parses. Here /etc/config is a small disk of
# its own with 0 to 12 kB free, and the package's oc_commit is killed at many moments: whatever the moment,
# the live file is the one from before or the whole new one. /tmp has luci-openclash, the setup script
fail() { umount /etc/config 2>/dev/null; echo "$*"; exit 1; }
sed -n '/^oc_commit() {/,/^}/p' /tmp/luci-openclash > /tmp/commit.sh
grep -q oc_commit /tmp/commit.sh || { echo "no oc_commit in the setup script"; exit 1; }
cat >> /tmp/commit.sh <<'E'
uci set firewall.office_cut=rule; uci set firewall.office_cut.enabled=0; uci set firewall.office_cut.name=new
oc_commit firewall
E
sum() { md5sum < /etc/config/firewall; }
rules() { uci -q show firewall | grep -c '=rule$'; }
rm -rf /tmp/config.was; cp -a /etc/config /tmp/config.was
mount -t tmpfs -o size=1m,mode=755 tmpfs /etc/config || exit 1
cp -a /tmp/config.was/. /etc/config/
i=0; while [ "$i" -lt 120 ]; do i=$((i + 1)); printf "\nconfig rule\n\toption name 'office %03d'\n\toption src 'wan'\n\toption proto 'tcp'\n\toption enabled '0'\n\toption target 'DROP'\n" "$i"; done >> /etc/config/firewall
cp -p /etc/config/firewall /tmp/fw.old; old=$(sum) had=$(rules)
# what uci itself makes of it with enough space
uci set firewall.office_cut=rule; uci set firewall.office_cut.enabled=0; uci set firewall.office_cut.name=new; uci commit firewall; new=$(sum)
[ "$old" != "$new" ] || fail "nothing to commit"

# how long one commit takes, in rounds of a loop: the kills are spread over that
cp -p /tmp/fw.old /etc/config/firewall; full=0
setsid sh /tmp/commit.sh >/dev/null 2>&1 & while kill -0 "$!" 2>/dev/null; do full=$((full + 1)); done; wait "$!"
n=0 cut=0 done=0 killed=0
for free in 0 1 2 3 4 5 6 7; do
   moment=-1; while [ "$moment" -lt 31 ]; do moment=$((moment + 1))
      rm -f /etc/config/fill /etc/config/.firewall*; cp -p /tmp/fw.old /etc/config/firewall; rm -f /tmp/.uci/firewall /etc/openclash_firewall.oc_new
      # left over from a run before
      echo "config half" > /etc/config/.firewall.oc_new
      dd if=/dev/zero of=/etc/config/fill bs=4096 2>/dev/null
      dd if=/dev/zero of=/etc/config/fill bs=4096 count=$(($(wc -c < /etc/config/fill) / 4096 - free)) 2>/dev/null
      setsid sh /tmp/commit.sh >/dev/null 2>&1 &
      p=$!; j=0
      while { [ "$j" -lt "$((full * moment / 28))" ] || [ "$moment" = 31 ]; } && kill -0 "$p" 2>/dev/null; do j=$((j + 1)); done
      kill -9 -"$p" 2>/dev/null && killed=$((killed + 1)); wait "$p" 2>/dev/null
      n=$((n + 1)); rm -f /tmp/.uci/firewall
      case "$(sum)" in "$old") ;; "$new") done=$((done + 1)) ;; *) cut=$((cut + 1)); worst="$(rules) of $had rules, and uci reads it without an error" ;; esac
   done
done
[ "$killed" -gt 30 ] || fail "only $killed kills of $n"
[ "$cut" = 0 ] || fail "the live firewall settings were cut short after $cut of $n runs: $worst"
# and with space, beside the same left-over file
rm -f /etc/config/fill; cp -p /tmp/fw.old /etc/config/firewall; echo "config half" > /etc/config/.firewall.oc_new
sh /tmp/commit.sh || fail "it fails with enough space"
[ "$(sum)" = "$new" ] || fail "not what uci itself writes"
[ -z "$(uci changes firewall)" ] && [ ! -e /etc/config/.firewall.oc_new ] || fail "something is left over"

# the same for the sections that older builds kept in /etc/openclash/uci, with values of several lines
{ sed -n '/^oc_commit() {/,/^}/p' /tmp/luci-openclash; sed -n '/^if \[ -f \/etc\/openclash\/uci\/openclash \]/,/^fi/p' /tmp/luci-openclash; } > /tmp/merge.sh
U=/etc/openclash/uci; [ ! -e $U ] || fail "$U is there already"
long="$(printf 'one\nconfig groups\n\toption it'\''s "two"')"
{ i=0; while [ "$i" -lt 120 ]; do i=$((i + 1)); printf "\nconfig office_rule\n\toption name 'office %03d'\n\toption text 'some more text to fill the file'\n" "$i"; done; } >> /etc/config/openclash
uci set openclash.office_long=office; uci set openclash.office_long.text="$long"; uci commit openclash
cp -p /etc/config/openclash /tmp/oc.keep
printf "\nconfig groups\n\toption name 'old'\n" >> /etc/config/openclash; cp -p /etc/config/openclash /tmp/oc.old
printf "config groups\n\toption name 'moved'\n" > /tmp/oc.moved
{ cat /tmp/oc.keep; echo; cat /tmp/oc.moved; } > /tmp/oc.both; uci -f /tmp/oc.both import openclash; merged=$(md5sum < /etc/config/openclash) before=$(md5sum < /tmp/oc.old) m=0 bad=0
for free in 0 1 2 3 4 5 6 7 8 9 10 40; do
   for moment in 4 9 14 19 24 28 31; do
      rm -f /etc/config/fill /etc/config/.openclash*; cp -p /tmp/oc.old /etc/config/openclash; mkdir -p $U; cp /tmp/oc.moved $U/openclash
      dd if=/dev/zero of=/etc/config/fill bs=4096 2>/dev/null
      dd if=/dev/zero of=/etc/config/fill bs=4096 count=$(($(wc -c < /etc/config/fill) / 4096 - free)) 2>/dev/null
      setsid sh /tmp/merge.sh >/dev/null 2>&1 &
      p=$!; j=0
      while { [ "$j" -lt "$((full * moment / 14))" ] || [ "$moment" = 31 ]; } && kill -0 "$p" 2>/dev/null; do j=$((j + 1)); done
      kill -9 -"$p" 2>/dev/null; wait "$p" 2>/dev/null; m=$((m + 1))
      # the old file only goes when its sections have moved
      case "$(md5sum < /etc/config/openclash)" in "$merged") ;; "$before") [ -f $U/openclash ] || bad=$((bad + 1)) ;; *) bad=$((bad + 1)) ;; esac
   done
done
now=$(md5sum < /etc/config/openclash) text=$(uci -q get openclash.office_long.text)
[ "$bad" = 0 ] || { rm -rf $U; fail "OpenClash's settings were cut short or lost sections after $bad of $m merges"; }
[ "$now" = "$merged" ] && [ ! -e $U ] && [ "$text" = "$long" ] || { rm -rf $U; fail "with enough space the sections are not merged"; }
# somebody may just be reading there
for i in 1 2 3 4 5 6 7 8 9 10; do umount /etc/config 2>/dev/null && break; sleep 1; done; ! grep -q " /etc/config tmpfs" /proc/mounts || fail "the settings of the test are still there"; rm -rf /tmp/config.was
echo "$m merges of old sections: whole each time; $n runs on a full disk, $killed killed: the live file was never cut, $done times new and whole" > /tmp/office-evidence
