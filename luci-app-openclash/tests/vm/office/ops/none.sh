# nothing at all, for a minute: the control of the harness itself
proves waited
up='echo "$(cut -d. -f1 /proc/uptime) s after boot $(cat /proc/sys/kernel/random/boot_id)"'
op() { local a; a=$(vm "$up"); sleep 60; prove waited vm "echo '$a'; $up"; }
