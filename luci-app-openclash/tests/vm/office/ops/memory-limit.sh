# instance 2 over its memory limit: its cgroup is capped at half of what the core uses
# and the kernel kills the core, while the office goes on. The cap is lifted after the first kill: under one
# that stays procd gives up after some more kills, and instance 2 stays off (../first-run.md)
proves killed-for-memory core-replaced
instance2_restart_allow "procd starts the killed core again"
prepare() {
   hot_install "$PACKAGE" && instance2_add
   # OpenWrt does not hand the memory controller to services by itself, and memory taken before it
   # is on is not counted: the core starts again under it
   local was; was=$(core_of 2)
   on_router 30 "cd /sys/fs/cgroup; for d in . services services/openclash_2; do echo +memory > \$d/cgroup.subtree_control || exit 1; done; set -- $was; kill -9 \$2"
   core_replaced 2 "$was"
}
op() {
   local was; was=$(core_of 2)
   on_router 90 "set -- $was
      cg=/sys/fs/cgroup\$(sed -n 's/^0:://p' /proc/\$2/cgroup) && n=\$(cat \$cg/memory.current) || exit 1
      echo \"\$cg: \$n bytes, capped at half\"
      echo \$((n / 2)) > \$cg/memory.max || exit 1
      i=0; while [ \$i -lt 30 ] && ! dmesg | grep -q \"Killed process \$2 (clash)\"; do sleep 1; i=\$((i + 1)); done
      echo max > \$cg/memory.max"
   prove killed-for-memory vm "set -- $was; dmesg | grep \"Memory cgroup out of memory: Killed process \$2 (clash)\""
   prove core-replaced core_replaced 2 "$was"
}
