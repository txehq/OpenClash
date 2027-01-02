# the first engineer's core killed while their network stays open: nothing of theirs leaves until it is back
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves core-killed
engineer_notices 1 "their core is away"
allow_replaced "openclash_11/*" "procd starts the killed core again"
prepare() { engineers_up; }
op() {
   local was; was=$(core_of 11)
   on_router 30 "set -- $was; kill -9 \$2"
   prove core-killed core_replaced 11 "$was"
   engineers_ready
}
