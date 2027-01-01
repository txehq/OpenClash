# the memory disk (/tmp) is nearly full for 80 s and then freed, nothing is installed: the control of tmp-full
op() {
   on_router 20 'n=$(df -k /tmp | awk "NR == 2 { print \$4 }"); dd if=/dev/zero of=/tmp/fill bs=1k count=$((n - 4096)) 2>/dev/null; df -k /tmp; free'
   sleep 80
   vm "rm -f /tmp/fill; df -k /tmp; uptime"
}
