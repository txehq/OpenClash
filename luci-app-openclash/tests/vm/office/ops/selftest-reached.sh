# self-test: a container becomes an office service, so engineers reach what is forbidden in this office
ENGINEERS=2
. "$OFF/router/engineers.sh"
want "reached eng1 forbidden" "its probe is answered"
want "reached eng2 forbidden" "its probe is answered"
want "internal eng* to a container (refused)" "and so is the check afterwards"
want "nft inet oc_office *" "the allow-list of the engineers' table"
prepare() { engineers_up; }
op() { on_router 20 "$NETCTL office 203.0.113.2 tcp 80"; }
