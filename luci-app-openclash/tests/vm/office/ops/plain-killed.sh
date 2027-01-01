# plain opkg over this version killed while it replaces the files, two instances, and nobody runs it
# again: the installed version comes back by itself, with its settings, and starts (TXE-13744)
. "$OFF/router/plain-allow.sh"
allow_package_files
instance2_allow
plain_allow
prepare() { hot_install "$PACKAGE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk
   on_router 300 'f=/usr/share/openclash/openclash_update.sh; list=/usr/lib/opkg/info/luci-app-openclash.list
      sums() { (cd /etc && find config openclash openclash_2 -type f ! -name "cache.db*" ! -path "*/history/*" -exec sha256sum {} + | sort -k 2; ls rc.d | grep openclash
         grep -v "^/etc/openclash/\|^/etc/config/\|^/etc/uci-defaults/" $list | sort | tr "\n" "\0" | xargs -0 md5sum; opkg status luci-app-openclash | grep Version; grep -c "^Package:" /usr/lib/opkg/status); }
      sums > /tmp/was; inode=$(ls -i $f)
      setsid opkg install /tmp/next.ipk > /tmp/plain.out 2>&1 < /dev/null &
      while [ "$(ls -i $f 2>/dev/null)" = "$inode" ]; do :; done
      killall -9 opkg; pkill -9 -f luci-app-openclash.post
      grep "^Configuring " /tmp/plain.out && { echo "it had finished"; exit 1; }
      echo "killed; files of the package missing: $(for p in $(cat /etc/openclash.keep/info/luci-app-openclash.list); do [ -e "$p" ] || echo x; done | grep -c x)"
      i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; echo "put back after $i s"
      sums > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      i=0; while [ "$(pidof clash | wc -w)" -lt 2 ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; echo "both cores run after $i s"
      [ "$i" -lt 60 ] && [ ! -e /etc/uci-defaults/00_openclash_keep ]' && core_ready 1 && core_ready 2
}
