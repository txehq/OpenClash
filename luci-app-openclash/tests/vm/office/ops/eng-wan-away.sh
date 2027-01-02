# the WAN down for 13 seconds and up again, beside two engineers
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"
proves wan-down wan-up
known_wan_away
known_rule_moves
for s in 1 2; do engineer_notices $s "the WAN is away"; done
prepare() { engineers_up; }
op() { wan_away; on_router 30 "$NETCTL ensure 1 && $NETCTL state 1"; engineers_ready; }
