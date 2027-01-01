# plain opkg over the released v0.48.002_p1, two instances: its old scripts run first, and the
# settings, the boot links and the files of both instances are still the same after it (TXE-13744)
. "$OFF/router/plain-allow.sh"
allow_package_files
instance2_allow
plain_allow
allow "process uhttpd/*" "the released version restarts the web servers (prepare)"
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk
   # not config/firewall: the old postrm moves a section in it. The office compares its content
   on_router 300 'sums() { (cd /etc && find config openclash openclash_2 -type f ! -path config/firewall ! -name "cache.db*" ! -path "*/history/*" -exec sha256sum {} + | sort -k 2; ls rc.d | grep openclash); }
      sums > /tmp/was
      opkg install /tmp/next.ipk || exit 1
      sums > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; grep -vxFf /tmp/now /tmp/was; exit 1; }
      [ ! -e /etc/openclash.keep ] && opkg status luci-app-openclash | grep "_p99$"' && core_ready 1 && core_ready 2
}
