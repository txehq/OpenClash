# the router's memory disk (/tmp) is nearly full when our package is installed over stock
# In some runs the router panics and restarts without Clash (../first-run.md): such a run fails
proves disk-full installed disk-freed
allow_package_files
ROUTER_TMP=/root
op() { fill_disk /tmp /tmp/fill 4096; hot_install "$PACKAGE"; sleep 70; free_disk /tmp /tmp/fill; }
