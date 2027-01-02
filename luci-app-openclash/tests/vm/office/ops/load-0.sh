# the numbers of the plan's section 6 with no engineer: idle, under load for 200 s, and the most that goes through
# needs OC_VM_MEM=4096 OC_VM_CPUS=4
. "$OFF/router/engineers.sh"; . "$OFF/router/load.sh"
proves measured
prepare() { hot_install "$PACKAGE" && table_for_engineers; }
op() { load_all; }
