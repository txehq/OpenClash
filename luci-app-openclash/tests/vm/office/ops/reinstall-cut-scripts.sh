# plain opkg install --force-reinstall, two instances, and opkg alone is killed at five moments while the installed package's scripts run, which go on alone:
# each time everything comes back by itself (TXE-13744)
. "$OFF/router/helpers.sh"
proves put-back
allow_package_files; rules_moved
known_plain_often 5 600
prepare() { hot_install "$PACKAGE" && instance2_add; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"; vm "cat > /tmp/rk.sh" < "$OFF/router/reinstall-killer.sh"
   put_package "$PACKAGE" /tmp/this.ipk
   on_router 900 'sh /tmp/rk.sh prerm-noted prerm-noted-slow postrm-begins postrm-slow postrm-looked'
   prove put-back evidence
   core_ready 1; core_ready 2
}
