# the upgrade of OpenClash cut off by a power failure beside two engineers, whose networks are made again after the boot
ENGINEERS=2
. "$OFF/router/helpers.sh"; . "$OFF/router/engineers.sh"
proves install-cut rebooted healed
allow_reboot
known_after_start 30
for s in 1 2; do engineer_notices $s "they have no network until it is made again"; done
prepare() { engineers_up && next_version "$PACKAGE" /work/next.ipk; }
op() { install_power_cut /work/next.ipk; healed "$PACKAGE"; core_ready 11; core_ready 12; engineers_nets 1 2; nets_settled; engineers_ready; }
