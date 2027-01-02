# the first engineer's core hangs for 15 seconds while their network stays open: nothing of theirs leaves
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves hung
engineer_notices 1 "their core hangs"
# the sockets of its UDP flows, which it would have closed in the meantime
known "listener udp :::<32768-60999>: gone (was: clash)" "TXE-13765 a core that hangs closes its idle UDP flows later" 0-9
prepare() { engineers_up; }
op() {
   local was; was=$(core_of 11)
   on_router 30 "set -- $was; kill -STOP \$2"
   prove hung vm "set -- $was; grep State: /proc/\$2/status | grep T"
   sleep 15
   on_router 30 "set -- $was; kill -CONT \$2"
   [ "$(core_of 11)" = "$was" ]
   engineers_ready
}
