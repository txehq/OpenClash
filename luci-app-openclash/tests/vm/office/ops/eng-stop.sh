# the first engineer stopped and started again: the portal only, their core stopped for ten seconds, started, opened
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves stopped started
engineer_notices 1 "they are stopped meanwhile"
allow_replaced "openclash_11/*" "their core is stopped and started"
allow_replaced "openclash_11-watchdog/*" "their core is stopped and started"
prepare() { engineers_up; }
op() {
   local was; was=$(core_of 11)
   on_router 60 "$NETCTL portal 1 && /etc/init.d/openclash_11 stop"
   prove stopped vm "! pgrep -f '^/etc/openclash_11/clash' && $NETCTL state 1"
   sleep 10
   on_router 120 "/etc/init.d/openclash_11 start"
   core_ready 11
   on_router 20 "$NETCTL open 1"
   prove started core_replaced 11 "$was"
   engineers_ready
}
