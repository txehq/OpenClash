# the numbers of the plan's section 6 with 31 engineers: idle, under load for 200 s, and the most that goes through
# needs OC_VM_MEM=4096 OC_VM_CPUS=4
DEVICES=31 WATCHED=0
. "$OFF/router/engineers.sh"; . "$OFF/router/load.sh"
proves measured
prepare() { engineers_up; }
op() { load_all; }
