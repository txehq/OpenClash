# the firewall restarted, beside two engineers
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/disturb.sh"
proves reloaded
known_fw
known_rule_moves
prepare() { engineers_up; }
op() { fw_restart; on_router 30 "$NETCTL ensure 1 && $NETCTL state 1"; engineers_ready; }
