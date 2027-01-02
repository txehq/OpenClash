#!/bin/bash
# steady: UDP that never pauses, as in calls, while the office list changes, the daemon starts again and gates close.
# The daemon's engine, gate and network are the real ones. Every change is carried out, whoever is not meant
# notices at most a short pause, and nothing gets through that should not
. /lab/lib.sh
D="python3 /lab/steady.py"; T=$(date +%s)
now() { date +%s.%3N; }
cores_up 60; put; clients
r 'cat > /tmp/api; chmod 755 /tmp/api' <<'A'
#!/bin/sh
# api <method> <path> [<json>]: the answer, or what came of the operation it began
a="curl -s -m 60 --unix-socket /tmp/run/admin.sock"
o=$($a -X "$1" ${3:+-H Content-Type:application/json -d "$3"} "http://x/v1/$2")
id=$(echo "$o" | jsonfilter -e @.op 2>/dev/null)
[ -n "$id" ] || { echo "$o"; exit; }
while :; do o=$($a "http://x/v1/ops/$id"); s=$(echo "$o" | jsonfilter -e @.state); [ "$s" = running ] || break; sleep 1; done
echo "$s: $(echo "$o" | jsonfilter -e '@.steps[*].message' | tr '\n' ' ')"
A
r 'grep -q ^ocportal: /etc/group || echo ocportal:x:900: >> /etc/group; mkdir -p /tmp/run /tmp/office
printf "config office office\n\toption enabled 1\nconfig portal portal\n\toption enabled 1\n" > /etc/config/oc-office'
start() { r 'OC_FAKE_WORLD=/tmp/world.json setsid /tmp/netctl daemon -state /tmp/office -run /tmp/run >> /tmp/daemon.log 2>&1 < /dev/null &'; }
stop() { r 'kill $(cat /proc/[0-9]*/stat | sed -n "s/^\([0-9]*\) (netctl) [^Z].*/\1/p" | while read p; do tr "\0" " " < /proc/$p/cmdline | grep -q "netctl daemon" && echo $p; done); sleep 1'; }
api() { r "/tmp/api $*" 2>/dev/null; }
list() { # list <what>: the office list, from "address protocol port" lines on stdin
   local rules; rules=$(sed 's/\(.*\) \(.*\) \(.*\)/{"address":"\1","protocol":"\2","port":\3}/' | paste -sd, -)
   want "$1" '^done' "$(api "PUT office-access '{\"rev\":$(api GET office-access | sed 's/.*"rev":\([0-9]*\).*/\1/'),\"rules\":[$rules]}'")"; }
gap() { # gap <what> <log> <word> <from>: since then no pause of half a second
   local g; g=$($D gap "$2" "$3" "$4" "$(now)"); want "$1" '^n=[1-9][0-9]+ gap=0\.[0-4]' "$g"; }
none() { # none <what> <log> <word> <from>: nothing came since then
   want "$1" '^n=0 ' "$($D gap "$2" "$3" "$4" "$(now)")"; }
after() { python3 -c "import sys; print(float(sys.argv[1]) + float(sys.argv[2]))" "$1" "$2"; }
# many other connections make the kernel's list long, as 31 people do. They end at the router, not in a core
fill() { ns ocA python3 -c "
import socket, time
for i in range(6000):
    if i % 200 == 0: time.sleep(0.05)
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.sendto(b'x', ('10.0.0.1', 30000 + i)); s.close()"; }
others() { # others <what> <from>: engineer 2 goes on
   gap "$1: UDP of e2 through the core" /tmp/st.e2 core "$2"; gap "$1: UDP of e2 to the office" /tmp/st.e2 office "$2"; gap "$1: DNS of e2" /tmp/st.e2 dns "$2"; }

ip -n ocA addr add 192.0.2.60/32 dev eth0; r 'ip route add 192.0.2.60/32 via 10.0.0.100'
ns ocA $D serve /tmp/got.10.0.0.100 10.0.0.100:7008 & ns ocA $D push /tmp/got.192.0.2.60 192.0.2.60:7008 &
start; sleep 3
for p in Alex Kim; do want "$p is set up" '^done' "$(api "POST engineers '{\"name\":\"$p\",\"email\":\"$p@example.com\",\"subscription\":\"https://sub.example.net/$p\"}'")"; done
ID1=$(api GET engineers | sed 's/.*"id":"\([^"]*\)","name":"Alex".*/\1/')
BASE="10.0.0.100 tcp 8088
10.0.0.100 udp 7008"
echo "$BASE" | list "the first list, before there is traffic"
LOAD=$(for _ in $(seq 20); do echo load=192.0.2.97:8097; done)
for n in 1 2; do ns e$n $D send /tmp/st.e$n /tmp/st.stop core=192.0.2.97:8097 office=10.0.0.100:7008 public=192.0.2.60:7008 dns=198.51.100.53:53 dns2=10.0.0.100:53 lease=10.40.$n.1:67 $LOAD & done
sleep 3; C=$(now); sleep 2; for n in 1 2; do for w in core office dns; do gap "before, e$n: $w" /tmp/st.e$n $w "$C"; done; done

echo "== a service that is in use through the core joins the list, and leaves it"
fill; C=$(now); printf '%s\n192.0.2.60 udp 7008\n' "$BASE" | list "it joins"; B=$(now); sleep 2
others "it joins" "$C"; gap "it gets what e1 sends" /tmp/got.192.0.2.60 10.40.1.50 "$(after "$B" 0.3)"; gap "and e1 hears it" /tmp/st.e1 public "$(after "$B" 0.3)"
fill; C=$(now); echo "$BASE" | list "it leaves"; B=$(now); sleep 2
others "it leaves" "$C"; none "it gets nothing of e1" /tmp/got.192.0.2.60 10.40.1.50 "$B"; none "nor of e2" /tmp/got.192.0.2.60 10.40.2.50 "$B"
for n in 1 2; do none "and e$n gets nothing of it, though it goes on sending" /tmp/st.e$n public "$B"; done
echo "== a service on port 53: DNS goes to the core all the same"
C=$(now); printf '%s\n10.0.0.100 udp 53\n' "$BASE" | list "it joins"; echo "$BASE" | list "it leaves"; others "DNS service" "$C"

echo "== the daemon starts again"
for i in 1 2 3; do
   fill; C=$(now); stop; start; sleep 6; others "start $i" "$C"; gap "start $i: UDP of e1 through the core" /tmp/st.e1 core "$C"
   want "start $i: the list is in force" '"in_force":true' "$(api GET office-access)"
done
echo "== the first change of a new process"
fill; stop; C=$(now); want "it is carried out" '^rc=0' "$(r "$P office 10.0.0.100 tcp 8088 10.0.0.100 tcp 8089 10.0.0.100 udp 7008 2>/dev/null; echo rc=\$?" | tail -1)"
want "the new service answers" '^open' "$(ns e1 $E try tcp 10.0.0.100 8089)"; others "first change" "$C"; start; sleep 4

echo "== the gate closes, but for the portal"
r "$P hear 60 19053 > /dev/null 2>&1 < /dev/null &"; C=$(now); want "stop" '^done' "$(api POST engineers/$ID1/stop)"; B=$(now); sleep 2
want "stopped" 'portal only' "$(r "$P state 1" 2>/dev/null)"; others "stop" "$C"; gap "DNS of e1 is answered by the portal" /tmp/st.e1 dns "$B"
none "nothing of e1 to the office" /tmp/got.10.0.0.100 10.40.1.50 "$B"; none "no answer to e1 through the core" /tmp/st.e1 core "$B"
want "start" '^done' "$(api POST engineers/$ID1/start)"; B=$(now); sleep 2; gap "e1 goes on" /tmp/st.e1 core "$(after "$B" 0.3)"
echo "== the gate closes for everything"
C=$(now); want "suspend" '^done' "$(api POST engineers/$ID1/suspend)"; B=$(now); sleep 2
want "suspended" 'blocked' "$(r "$P state 1" 2>/dev/null)"; others "suspend" "$C"
none "nothing of e1 to the office" /tmp/got.10.0.0.100 10.40.1.50 "$B"; for w in core office dns; do none "no answer to e1: $w" /tmp/st.e1 $w "$B"; done
echo "== an engineer is deleted"
pkill -f "steady.py push" # what it sends to an address that no longer exists goes where the router sends every unknown one
C=$(now); want "delete" '^done' "$(api "DELETE engineers/$ID1 '{\"confirm_name\":\"Alex\"}'")"; sleep 1; others "delete" "$C"
r 'grep -c level=ERROR /tmp/daemon.log; grep level=ERROR /tmp/daemon.log | cut -c1-200 | sort | uniq -c | head -5'
want "the daemon had no error" '^0$' "$(r 'grep -c level=ERROR /tmp/daemon.log')"
# more than the VM can take is lost before the router, on the way to its LAN port
echo "note: lost before the router: $(cat /sys/class/net/ocTapA/statistics/tx_dropped) of $(cat /sys/class/net/ocTapA/statistics/tx_packets)"
touch /tmp/st.stop; wan steady "$T"; echo "DONE fails=$FAILS"
