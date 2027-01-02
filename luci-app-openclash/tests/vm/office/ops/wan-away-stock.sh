# the WAN down for 13 seconds and up again, on stock OpenClash: what it does without us
. "$OFF/router/disturb.sh"
proves wan-down wan-up
known_wan_away
op() { wan_away; }
