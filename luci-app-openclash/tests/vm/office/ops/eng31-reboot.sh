# a reboot with 31 engineers, whose networks are made again after it
# needs OC_VM_MEM=4096 OC_VM_CPUS=4
ENGINEERS=31
. "$OFF/router/engineers.sh"
proves rebooted
allow_reboot
known_after_start 30
for s in $(seq 1 31); do engineer_notices $s "they have no network until it is made again"; done
prepare() { engineers_up; }
op() { reboot_router; for n in $(seq 11 41); do core_ready $n; done; engineers_nets 1 31; nets_settled; engineers_ready 180; }
