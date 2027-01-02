# a setting of the WAN changed, the network reloaded, and both back, beside two engineers
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"
proves reloaded
prepare() { engineers_up; }
op() { net_reload; on_router 30 "$NETCTL ensure 1 && $NETCTL state 1"; engineers_ready; }
