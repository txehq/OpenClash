# the first engineer's core over its memory limit: the kernel kills it, nothing of theirs leaves, and nobody else notices
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves killed-for-memory core-replaced
engineer_notices 1 "their core is away"
allow_replaced "openclash_11/*" "procd starts the killed core again"
prepare() {
   engineers_up
   # as in memory-limit: the memory controller is not on for services by itself, and counts from a start under it
   local was; was=$(core_of 11)
   on_router 30 "cd /sys/fs/cgroup; for d in . services services/openclash_11; do echo +memory > \$d/cgroup.subtree_control || exit 1; done; set -- $was; kill -9 \$2"
   core_replaced 11 "$was"; engineers_ready
}
op() {
   local was; was=$(core_of 11)
   on_router 90 "set -- $was
      cg=/sys/fs/cgroup\$(sed -n 's/^0:://p' /proc/\$2/cgroup) && n=\$(cat \$cg/memory.current) || exit 1
      echo \$((n / 2)) > \$cg/memory.max || exit 1
      i=0; while [ \$i -lt 30 ] && ! dmesg | grep -q \"Killed process \$2 (clash)\"; do sleep 1; i=\$((i + 1)); done
      echo max > \$cg/memory.max"
   prove killed-for-memory vm "set -- $was; dmesg | grep \"Memory cgroup out of memory: Killed process \$2 (clash)\""
   prove core-replaced core_replaced 11 "$was"; engineers_ready
}
