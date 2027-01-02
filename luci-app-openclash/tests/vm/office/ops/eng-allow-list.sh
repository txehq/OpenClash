# an office service allowed while an engineer sends UDP all the time, as in a call, and taken off the list again: it is set,
# both engineers stay online, and the office notices nothing (refused until TXE-13749's PR 27)
ENGINEERS=2
. "$OFF/router/engineers.sh"
proves allowed not-allowed
for s in 1 2; do engineer_notices $s "their connections are ended once, so that the list holds for them too"; done
prepare() { engineers_up; }
service() { ip netns exec eng1 timeout 3 bash -c "exec 3<>/dev/tcp/203.0.113.2/7007; echo the-service >&3; head -n 1 <&3"; }
op() {
   ip netns exec eng1 python3 -c "
import socket, time
s, end = socket.socket(socket.AF_INET, socket.SOCK_DGRAM), time.time() + 20
while time.time() < end: s.sendto(b'x' * 200, ('203.0.113.241', 7008)); time.sleep(0.005)" &
   sleep 2
   on_router 30 "$NETCTL office 203.0.113.2 tcp 7007"; prove allowed service; engineers_ready 10
   on_router 30 "$NETCTL office"; prove not-allowed eval "! service | grep service && echo 'no answer any more'"; engineers_ready 10
   kill -0 $! # it has sent all the time
   wait $!
}
