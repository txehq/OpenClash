# the same upgrade, killed while opkg replaces the files, and not repeated: the installed version comes
# back by itself
. "$OFF/router/helpers.sh"
proves install-cut healed
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() { install_killed /work/next.ipk; healed "$RELEASE"; }
