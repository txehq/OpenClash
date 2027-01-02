# the same with our package, beside two engineers who are not turned off before: without the packages nothing of theirs runs,
# and after them their cores start again, and their networks are made again
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/firmware.sh"
proves flashed shut rebooted
allow_reboot
known_after_start 30
for s in 1 2; do engineer_notices $s "they have no network until it is made again"; done
prepare() { engineers_up; fw_keep; fw_image /work/fw.gz; }
op() {
   fw_flash /work/fw.gz
   prove shut vm "! ip link show type vlan | grep oceng && ! pidof clash && echo 'no network and no core of an engineer'"
   fw_packages "$PACKAGE"; reboot_router
   core_ready 11; core_ready 12; put_netctl; engineers_nets 1 2; nets_settled; engineers_ready
}
