# self-test: one packet to an address that only engineers ask for leaves the router directly
ENGINEERS=2
. "$OFF/router/engineers.sh"
want "leak icmp 10.0.2.15 -> 203.0.113.241:0" "the router's own ping"
prepare() { engineers_up; }
op() { on_router 20 "ping -c 1 -W 1 203.0.113.241; true"; }
