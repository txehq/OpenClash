# plain opkg over this version killed while it replaces the files, two instances, and nobody runs it
# again: the installed version comes back by itself, with its settings, and starts (TXE-13744)
. "$OFF/router/helpers.sh"
proves put-back same-rules
known_plain one
# instance 1 starts again and 2 does not: its rules move behind. "same-rules" shows that they are the same
for p in forward input output srcnat dstnat "mangle_*" "nat_*"; do allow "nft inet fw4 chain $p: *" "the same rules in another order"; done
for p in "" "gone*"; do allow "policy-rule IPv4 priority 99*: $p*\"table\": \"354\"*" "the same rule in another place, as instance 1 starts after 2"; done
prepare() { hot_install "$PACKAGE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   put_package /work/next.ipk /tmp/next.ipk
   on_router 200 'f=/usr/share/openclash/openclash_update.sh
      { nft list table inet fw4 | sed "s/counter packets [0-9]* bytes [0-9]*/counter/"; ip rule | sed "s/^[0-9]*://"; } | sort > /tmp/rules
      sh /tmp/office-sums.sh > /tmp/was; inode=$(ls -i $f)
      setsid opkg install /tmp/next.ipk > /tmp/plain.out 2>&1 < /dev/null &
      while [ "$(ls -i $f 2>/dev/null)" = "$inode" ]; do :; done
      killall -9 opkg; kill -9 $(pgrep -f luci-app-openclash.post) 2>/dev/null
      grep "^Configuring " /tmp/plain.out && { echo "it had finished"; exit 1; }
      gone=$(for p in $(cat /etc/openclash.keep/info/luci-app-openclash.list); do [ -e "$p" ] || echo x; done | grep -c x)
      i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; echo "put back after $i s"
      sh /tmp/office-sums.sh > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      n=0; while [ "$(pidof clash | wc -w)" -lt 2 ] && [ "$n" -lt 60 ]; do sleep 1; n=$((n + 1)); done
      [ "$n" -lt 60 ] && [ ! -e /etc/uci-defaults/00_openclash_keep ] || exit 1
      echo "killed with $gone files of the package missing; after $i s all $(wc -l < /tmp/was) lines are as before, and both cores run after $n s more" > /tmp/office-evidence'
   prove put-back evidence
   core_ready 1 && core_ready 2
   on_router 60 '{ nft list table inet fw4 | sed "s/counter packets [0-9]* bytes [0-9]*/counter/"; ip rule | sed "s/^[0-9]*://"; } | sort > /tmp/rules.now
      cmp /tmp/rules /tmp/rules.now || { grep -vxFf /tmp/rules /tmp/rules.now; echo ---; grep -vxFf /tmp/rules.now /tmp/rules; exit 1; }
      echo "the same $(wc -l < /tmp/rules) firewall and policy rules" > /tmp/office-evidence'
   prove same-rules evidence
}
