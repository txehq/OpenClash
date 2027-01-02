# nothing at all beside two engineers at work: the control of everything that runs beside them
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves waited
prepare() { engineers_up; }
op() { sleep 60; prove waited vm "cut -d' ' -f1 /proc/uptime"; }
