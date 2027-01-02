# the disk full for 70 s beside two engineers, one of whose cores is killed meanwhile: it comes back, and nothing leaves past it
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves disk-full core-killed disk-freed
engineer_notices 1 "their core is away"
allow_replaced "openclash_11/*" "procd starts the killed core again"
prepare() { engineers_up; }
op() {
   local was; fill_disk / /fill 0
   was=$(core_of 11); on_router 30 "set -- $was; kill -9 \$2"
   prove core-killed core_replaced 11 "$was"; engineers_ready
   sleep 65; free_disk / /fill
}
