# the next version installed with plain opkg, two instances: it stops the cores, as always, but the
# settings, the boot links and the files of every instance are the same after it (TXE-13744)
. "$OFF/router/plain-allow.sh"
allow_package_files
instance2_allow
plain_allow
prepare() { hot_install "$PACKAGE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk
   on_router 300 'sums() { (cd /etc && find config openclash openclash_2 -type f ! -name "cache.db*" ! -path "*/history/*" -exec sha256sum {} + | sort -k 2; ls rc.d | grep openclash); }
      sums > /tmp/was
      opkg install /tmp/next.ipk || exit 1
      sums > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; grep -vxFf /tmp/now /tmp/was; exit 1; }
      i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 20 ]; do sleep 1; i=$((i + 1)); done; sleep 2
      [ ! -e /etc/openclash.keep ] && [ ! -e /etc/uci-defaults/00_openclash_keep ] && opkg status luci-app-openclash | grep "_p99$"' && core_ready 1 && core_ready 2
}
