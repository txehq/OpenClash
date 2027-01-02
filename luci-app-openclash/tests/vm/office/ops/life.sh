# one life in one piece: stock, our package, two engineers, one stopped, one deleted and replaced, an upgrade, all
# turned off, every core removed, back to stock with the helper: the office is as it was, and never noticed more than
# what the install and the way back do
DEVICES=2
. "$OFF/router/engineers.sh"
proves installed engineers installed off installed
allow_package_files
known_web_restart 1 1 600
known_nginx_files
known "process openclash_11-watchdog/openclash_11-watchdog: new: not running" "TXE-13741 procd keeps an empty entry of the removed instance"
known "process openclash_12-watchdog/openclash_12-watchdog: new: not running" "TXE-13741 procd keeps an empty entry of the removed instance"
prepare() { next_version "$PACKAGE" /work/next.ipk; }
op() {
   engineers_up
   prove engineers vm "$NETCTL state 1; $NETCTL state 2"
   on_router 60 "$NETCTL portal 1 && /etc/init.d/openclash_11 stop && /etc/init.d/openclash_11 start"; core_ready 11
   on_router 20 "$NETCTL open 1"; engineers_ready
   on_router 30 "$NETCTL block 2 && $NETCTL remove 2"; engineers_gone 2 2
   engineers_cores 2 2; engineers_nets 2 2; nets_settled; engineers_ready
   hot_install /work/next.ipk; engineers_ready
   on_router 60 "$NETCTL off"
   prove off vm "! ip link show oceng1 2>/dev/null && ! ip link show oceng2 2>/dev/null && ! nft list table inet oc_office 2>/dev/null && ! nft list table inet oc_office_limits 2>/dev/null && echo 'no interface or table is left'"
   engineers_gone 1 2
   on_router 20 "rm $NETCTL /etc/config/openclash_instances"; table_as_before
   hot_rollback
}
