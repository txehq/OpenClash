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
      kill -9 -- -"$p" 2>/dev/null && killed=$((killed + 1)); wait "$p" 2>/dev/null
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
umount /etc/config; rm -rf /tmp/config.was
echo "$n runs on a full disk, $killed killed: the live file was never cut, $done times new and whole" > /tmp/office-evidence
