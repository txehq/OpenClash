# plain opkg over stock, with an old copy of the settings in /tmp, which stock's scripts would put in
# place of the real ones: refused before anything is deleted, and right the second time (TXE-13744)
. "$OFF/router/helpers.sh"
proves refused installed same
allow_package_files
known_nginx_files
known_plain one 2 30
known_old_postrm 45
allow "file /etc/openclash/custom/openclash_custom_rules.list*" "the user's change, below"
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   put_package "$PACKAGE" /tmp/office-pkg.ipk
   # only one custom file differs, and not in its size
   on_router 200 'cp /etc/config/openclash /tmp/openclash.bak; cp -a /etc/openclash /tmp/openclash
      f=custom/openclash_custom_rules.list; printf "%s\n" "#- DOMAIN,new.example,DIRECT" > /etc/openclash/$f; printf "%s\n" "#- DOMAIN,old.example,DIRECT" > /tmp/openclash/$f
      sh /tmp/office-sums.sh settings > /tmp/was; list=/usr/lib/opkg/info/luci-app-openclash.list; cp $list /tmp/list
      rc=0; opkg install /tmp/office-pkg.ipk > /tmp/o 2>&1 || rc=$?; cat /tmp/o
      sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || exit 1
      [ "$rc" != 0 ] && opkg status luci-app-openclash | grep "^Version: 0.48.002$" || exit 1
      i=0; while [ -z "$(pidof clash)" ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; [ "$i" -lt 60 ] || { echo "the core is not back"; exit 1; }
      # opkg drops the files that both versions have from this list: the next upgrade would not stop the cores
      cmp /tmp/list $list || exit 1
      echo "rc=$rc, $(grep refused /tmp/o | head -n 1); still $(opkg status luci-app-openclash | grep "^Version"), the core is back after $i s" > /tmp/office-evidence'
   prove refused evidence
   core_ready 1
   install_with "$PACKAGE" on_router 300 "opkg install /tmp/office-pkg.ipk"
   on_router 60 'sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now && echo "the same $(wc -l < /tmp/was) settings, files and boot links" > /tmp/office-evidence'
   prove same evidence
   core_ready 1
}
