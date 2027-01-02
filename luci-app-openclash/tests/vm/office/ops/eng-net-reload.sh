# a setting of the WAN changed, the network reloaded, and both back, beside two engineers
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"
proves reloaded
known_net_reload "eng1 tcp" "eng2 tcp" "eng1 new connections" "eng2 new connections" "eng1 new connections by name" "eng2 new connections by name"
prepare() { engineers_up; }
op() { net_reload; on_router 30 "$NETCTL ensure 1 && $NETCTL state 1"; engineers_ready; }
