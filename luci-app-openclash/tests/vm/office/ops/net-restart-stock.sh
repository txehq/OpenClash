# the whole network restarted (/etc/init.d/network restart), on stock OpenClash: what it does without us
. "$OFF/router/disturb.sh"
proves restarted
known_net_restart 3
op() { net_restart; }
