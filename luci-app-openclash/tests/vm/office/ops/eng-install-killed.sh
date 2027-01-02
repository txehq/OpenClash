# the upgrade of OpenClash killed half-way beside two engineers, and not repeated: the installed version comes back by itself
ENGINEERS=2
. "$OFF/router/helpers.sh"; . "$OFF/router/engineers.sh"
proves install-cut healed
prepare() { engineers_up && next_version "$PACKAGE" /work/next.ipk; }
op() { install_killed /work/next.ipk; healed "$PACKAGE"; engineers_ready; }
