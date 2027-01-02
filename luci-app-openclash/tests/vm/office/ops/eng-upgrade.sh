# the next version of luci-app-openclash installed with the helper beside two engineers: nobody notices, they neither
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves installed
allow_package_files
prepare() { engineers_up && next_version "$PACKAGE" /work/next.ipk; }
op() { hot_install /work/next.ipk; }
