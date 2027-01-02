# nothing at all beside 31 engineers at work, for three minutes
# needs OC_VM_MEM=4096 OC_VM_CPUS=4
ENGINEERS=31
. "$OFF/router/engineers.sh"
proves waited
prepare() { engineers_up; }
up='echo "$(cut -d. -f1 /proc/uptime) s after boot $(cat /proc/sys/kernel/random/boot_id)"'
op() { local a; a=$(vm "$up"); sleep 180; prove waited vm "echo '$a'; $up"; }
