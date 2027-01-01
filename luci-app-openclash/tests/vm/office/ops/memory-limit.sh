# instance 2 over its memory limit: its cgroup is capped at half of what the core uses
# and the kernel kills the core, while the office goes on
instance2_allow
known_dnsmasq_restart
prepare() {
   hot_install "$PACKAGE" && instance2_add &&
   # OpenWrt does not hand the memory controller to services by itself, and memory taken before it
   # is on is not counted: the core starts again under it
   on_router 60 'cd /sys/fs/cgroup; for d in . services services/openclash_2; do echo +memory > $d/cgroup.subtree_control || exit 1; done
      old=$(pgrep -f "clash -d /etc/openclash_2 "); kill -9 $old; i=0
      while [ "$i" -lt 40 ]; do p=$(pgrep -f "clash -d /etc/openclash_2 "); [ -n "$p" ] && [ "$p" != "$old" ] && exit 0; sleep 1; i=$((i + 1)); done; exit 1'
}
op() {
   on_router 90 'cg=/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/$(pgrep -f "clash -d /etc/openclash_2 ")/cgroup)
      n=$(cat $cg/memory.current) || exit 1
      echo "$cg: $n bytes, capped at half"
      before=$(dmesg | grep -c "Memory cgroup out of memory")
      echo $((n / 2)) > $cg/memory.max || exit 1
      sleep 20
      after=$(dmesg | grep -c "Memory cgroup out of memory")
      echo "killed for memory: $((after - before)) times"; [ "$after" -gt "$before" ]'
}
