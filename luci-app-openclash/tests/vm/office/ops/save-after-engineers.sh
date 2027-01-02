# two engineers set up, "Save & Apply" in LuCI, both removed, and again: neither reloads the firewall
DEVICES=2
. "$OFF/router/engineers.sh"
proves installed saved saved
allow_package_files
known_nginx_files
for s in 1 2; do known "process openclash_$((10 + s))-watchdog/openclash_$((10 + s))-watchdog: new: not running" "TXE-13741 procd keeps an empty entry of the removed instance"; done
save() { on_router 60 "reload_config; sleep 20"; prove saved vm "ls -la /var/run/config.md5"; }
op() {
   engineers_up; save
   on_router 60 "$NETCTL off"; engineers_gone 1 2
   on_router 20 "rm $NETCTL /etc/config/openclash_instances"; table_as_before; save
}
