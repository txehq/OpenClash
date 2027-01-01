# plain opkg over stock, with an old copy of the settings in /tmp, which stock's scripts would put in
# place of the real ones: refused before anything is deleted, and right the second time (TXE-13744)
. "$OFF/router/plain-allow.sh"
allow_package_files
plain_allow
allow "file /etc/openclash/custom/openclash_custom_rules.list*" "the user's change, below"
prepare() { put_package "$PACKAGE" /tmp/office-pkg.ipk; }
op() {
   # only one custom file differs, and not in its size
   on_router 300 'cp /etc/config/openclash /tmp/openclash.bak; cp -a /etc/openclash /tmp/openclash
      f=custom/openclash_custom_rules.list; printf "%s\n" "#- DOMAIN,new.example,DIRECT" > /etc/openclash/$f; printf "%s\n" "#- DOMAIN,old.example,DIRECT" > /tmp/openclash/$f
      sums() { (cd /etc && sha256sum config/* openclash/custom/* openclash/overwrite/* openclash/config/*; ls rc.d | grep openclash); }
      sums > /tmp/was; list=/usr/lib/opkg/info/luci-app-openclash.list; cp $list /tmp/list
      opkg install /tmp/office-pkg.ipk; rc=$?; echo "with a stale copy: rc=$rc"
      sums > /tmp/now; cmp /tmp/was /tmp/now || exit 1
      opkg status luci-app-openclash | grep "^Version: 0.48.002$" && [ "$rc" != 0 ] || exit 1
      i=0; while [ -z "$(pidof clash)" ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; echo "the core is back after $i s"; [ "$i" -lt 60 ] || exit 1
      # opkg drops the files that both versions have from this list: the next upgrade would not stop the cores
      cmp /tmp/list $list' &&
   core_ready 1 &&
   on_router 300 'sums() { (cd /etc && sha256sum config/* openclash/custom/* openclash/overwrite/* openclash/config/*; ls rc.d | grep openclash); }
      opkg install /tmp/office-pkg.ipk && sums > /tmp/now && cmp /tmp/was /tmp/now' && core_ready 1
}
