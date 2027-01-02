# the same with our package, beside two engineers who are not turned off before: without the packages nothing of theirs runs,
# and after them their cores start again, and their networks are made again
ENGINEERS=2
. "$OFF/router/engineers.sh"; . "$OFF/router/firmware.sh"
proves too-big flashed shut rebooted
known_firmware
sometimes "file /etc/openclash/core/core: new: link:/etc/openclash/core" "TXE-13765 two instances that start at the same moment both make the link to the core, one inside the other"
known_after_start 30
for s in 1 2; do engineer_notices $s "they have no network until it is made again"; done
prepare() { engineers_up; fw_keep; fw_image /work/fw.gz; }
op() {
   fw_flash /work/fw.gz
   prove shut vm "! ls /sys/class/net | grep oceng && ! pidof clash && echo 'no network and no core of an engineer'"
   fw_packages "$PACKAGE"; fw_reboot
   core_ready 11; core_ready 12; put_netctl; engineers_nets 1 2; nets_settled; engineers_ready
}
