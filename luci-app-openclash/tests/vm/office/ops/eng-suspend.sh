# the first engineer's network shut for ten seconds and opened again: the second engineer and the office notice nothing
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves shut open
engineer_notices 1 "their network is shut meanwhile"
prepare() { engineers_up; }
op() {
   on_router 20 "$NETCTL block 1"
   prove shut vm "$NETCTL state 1 | grep 'access: blocked'"
   sleep 10
   on_router 20 "$NETCTL open 1"
   prove open vm "$NETCTL state 1 | grep 'access: open'"
   engineers_ready
}
