# a reboot with two engineers, whose networks are made again after it: nothing of theirs leaves before or after
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves rebooted
allow_reboot
known_after_start 30
for s in 1 2; do engineer_notices $s "they have no network until it is made again"; done
prepare() { engineers_up; }
op() { reboot_router; core_ready 11; core_ready 12; engineers_nets 1 2; nets_settled; engineers_ready; }
