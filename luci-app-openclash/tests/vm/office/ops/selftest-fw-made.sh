# self-test: the rules of firewall4 made anew by something that does not say so
. "$OFF/router/disturb.sh"
want "firewall rules of firewall4" "another generation of the rules"
want "past *" "its clients leave directly meanwhile"
want "gap *" "and some wait"
want "broken *" "or are cut off"
want "lost udp through Clash" "an open UDP flow can stay past Clash"
op() { on_router 60 "fw4 reload"; }
