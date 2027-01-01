# the memory disk (/tmp) is nearly full for 80 s and then freed, nothing is installed: the control of tmp-full
proves disk-full disk-freed
ROUTER_TMP=/root
op() { fill_disk /tmp /tmp/fill 4096; sleep 80; free_disk /tmp /tmp/fill; }
