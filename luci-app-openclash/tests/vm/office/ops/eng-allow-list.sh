# an office service allowed while an engineer sends UDP all the time, as in a call: refused, and the service stays shut;
# allowed while both networks are shut, and taken off the list the same way. The office notices nothing
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves allowed not-allowed
known "operation reported: rc=1: error: <1-99> connections could not be ended" "TXE-13765 the first change of the list after a start ends every UDP flow, and one in use is back at once"
for s in 1 2; do engineer_notices $s "their networks are shut for the change"; done
prepare() { engineers_up; }
service() { ip netns exec eng1 timeout 3 bash -c "exec 3<>/dev/tcp/203.0.113.2/7007; echo the-service >&3; head -n 1 <&3"; }
change() { on_router 60 "$NETCTL block 1 && $NETCTL block 2 && $NETCTL office $1 && $NETCTL open 1 && $NETCTL open 2"; }
op() {
   ip netns exec eng1 python3 -c "
import socket, time
s, end = socket.socket(socket.AF_INET, socket.SOCK_DGRAM), time.time() + 15
while time.time() < end: s.sendto(b'x' * 200, ('203.0.113.241', 7008)); time.sleep(0.005)" &
   sleep 2
   reports on_router 30 "$NETCTL office 203.0.113.2 tcp 7007"
   ! service | grep service || { echo "the service answers although it was refused"; return 1; }
   wait $!
   # the probes send UDP too, and on a busy router that is enough. So the networks are shut for the moment
   change "203.0.113.2 tcp 7007"; prove allowed service
   change ""; prove not-allowed eval "! service | grep service && echo 'no answer any more'"
}
