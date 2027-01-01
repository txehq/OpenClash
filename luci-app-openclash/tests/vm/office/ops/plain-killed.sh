# plain opkg over this version killed while it replaces the files, two instances, and nobody runs it
# again: the installed version comes back by itself, with its settings, and starts (TXE-13744)
. "$OFF/router/plain-allow.sh"
allow_package_files
instance2_allow
plain_allow
# instance 1 starts again and 2 does not: its rules move behind. "rules" below shows that they are the same
for p in "forward" "input" "output" "srcnat" "dstnat" "mangle_*" "nat_*"; do allow "nft inet fw4 chain $p: *" "the same rules in another order"; done
allow "policy-rule IPv4 priority 99*: *\"table\": \"354\"*" "the same rule in another place, as instance 1 starts after 2"
prepare() { hot_install "$PACKAGE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk
   on_router 300 'f=/usr/share/openclash/openclash_update.sh; list=/usr/lib/opkg/info/luci-app-openclash.list
      sums() { (cd /etc && find config openclash openclash_2 -type f ! -name "cache.db*" ! -path "*/history/*" -exec sha256sum {} + | sort -k 2; ls rc.d | grep openclash
         grep -v "^/etc/openclash/\|^/etc/config/\|^/etc/uci-defaults/" $list | sort | tr "\n" "\0" | xargs -0 md5sum 2>/dev/null; opkg status luci-app-openclash | grep Version; grep -c "^Package:" /usr/lib/opkg/status); }
      rules() { nft list table inet fw4 | sed "s/counter packets [0-9]* bytes [0-9]*/counter/" | sort; }
      rules > /tmp/rules; sums > /tmp/was; inode=$(ls -i $f)
      setsid opkg install /tmp/next.ipk > /tmp/plain.out 2>&1 < /dev/null &
      while [ "$(ls -i $f 2>/dev/null)" = "$inode" ]; do :; done
      killall -9 opkg; kill -9 $(pgrep -f luci-app-openclash.post) 2>/dev/null
      grep "^Configuring " /tmp/plain.out && { echo "it had finished"; exit 1; }
      echo "killed; files of the package missing: $(for p in $(cat /etc/openclash.keep/info/luci-app-openclash.list); do [ -e "$p" ] || echo x; done | grep -c x)"
      i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; echo "put back after $i s"
      sums > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      i=0; while [ "$(pidof clash | wc -w)" -lt 2 ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; echo "both cores run after $i s"
      [ "$i" -lt 60 ] && [ ! -e /etc/uci-defaults/00_openclash_keep ]' && core_ready 1 && core_ready 2 &&
   on_router 60 'nft list table inet fw4 | sed "s/counter packets [0-9]* bytes [0-9]*/counter/" | sort > /tmp/rules.now
      cmp /tmp/rules /tmp/rules.now && echo "the same $(wc -l < /tmp/rules) firewall lines" || { grep -vxFf /tmp/rules /tmp/rules.now; echo ---; grep -vxFf /tmp/rules.now /tmp/rules; exit 1; }'
}
