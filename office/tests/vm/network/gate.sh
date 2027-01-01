#!/bin/bash
# gate: closing ends what is open, only that engineer's, and nothing revives
. /lab/lib.sh
cores_up 60; install; r "$P open 1; $P open 2"; clients
# an office service that sends as fast as it can, and one that ticks
ip netns exec ocA python3 /lab/ticker.py 10.0.0.100 8090 & 
ip netns exec ocA python3 /lab/dl.py serve 10.0.0.100 8091 &
sleep 1
r "$P office 10.0.0.100 tcp 8088 10.0.0.100 tcp 8090 10.0.0.100 tcp 8091"
T=$(date +%s)
round() { # round <label>
   local n p=''; rm -f /tmp/stop.* /tmp/dl.*; echo "== $1"
   for n in e1 e2; do
      ns $n $E stream /tmp/stop.stream > /tmp/stream.$n & p="$p $!"
      ns $n python3 /lab/ticker.py client 10.0.0.100 8090 12 > /tmp/tick.$n & p="$p $!"
      ns $n python3 /lab/dl.py 10.0.0.100 8091 11 > /tmp/dl.$n & p="$p $!"
   done
   sleep 4; r "grep -c OFFLOAD /proc/net/nf_conntrack | sed 's/^/offloaded flows: /'; $P block 1; $P state 1"; C=$(date +%s.%N | cut -c1-12)
   r 'grep "src=10.40.1" /proc/net/nf_conntrack | wc -l | sed "s/^/entries of e1 after closing: /"'
   sleep 1.5; r "$P open 1"; sleep 5; touch /tmp/stop.stream; sleep 2; wait $p
   echo "closed at $C"; for n in e1 e2; do echo "$n | $(cat /tmp/stream.$n) | $(cat /tmp/tick.$n) | $(cat /tmp/dl.$n)"; done
   python3 - "$C" <<'P' && ok "$1: everything of e1 ended within 0.6 s and stayed so; e2 went on" || bad "$1: see above"
import re,sys
c=float(sys.argv[1]); bad=[]
for n in ("tick","dl"):
    a=open(f"/tmp/{n}.e1").read(); b=open(f"/tmp/{n}.e2").read()
    last=float(re.search(r"last=([\d.]+)",a)[1])
    if last>c+0.6: bad.append(f"{n} of e1 went on {last-c:.1f} s")
    if "end=open" not in b or float(re.search(r"last=([\d.]+)",b)[1])<c+6: bad.append(f"{n} of e2 broke")
# a client that only listens is not told; what counts is that nothing came after the closing
s=open("/tmp/stream.e1").read(); gap=float(re.search(r"gap=([\d.]+)",s)[1])
if gap<6: bad.append(f"the proxied stream of e1 came back after {gap} s")
if "answered" not in s: bad.append("no UDP")
if not re.search(r"tcp ticks=\d+ gap=0\.\d end=open",open("/tmp/stream.e2").read()): bad.append("the proxied stream of e2 broke")
print(bad); sys.exit(bool(bad))
P
   want "e1 works again" 'exit=127.0.1.11' "$(ns e1 $E get whoami.test)"
}
round "no offloading"
r 'uci set firewall.@defaults[0].flow_offloading=1; fw4 -q reload; uci revert firewall; nft add flowtable inet fw4 ft "{ hook ingress priority 0; devices = { eth0 }; }"; nft list flowtables | grep devices; '"$P inspect 1"
round "with offloading on the bridge port"
echo "== a service with a public address leaves the list"
ip -n ocA addr add 192.0.2.60/32 dev eth0; ip netns exec ocA python3 /lab/ticker.py 192.0.2.60 8090 & sleep 1
r "ip route add 192.0.2.60/32 via 10.0.0.100; $P office 10.0.0.100 tcp 8088 192.0.2.60 tcp 8090 10.0.0.100 tcp 8091"
ns e1 python3 /lab/ticker.py client 192.0.2.60 8090 8 > /tmp/tick.a & ns e1 python3 /lab/dl.py 10.0.0.100 8091 8 > /tmp/dl.a & sleep 3
r "$P office 10.0.0.100 tcp 8088 10.0.0.100 tcp 8091"; C=$(date +%s); sleep 6
L=$(sed 's/.*last=\([0-9]*\).*/\1/' /tmp/tick.a); [ "$L" -le $((C + 1)) ] && ok "the service that left fell silent at once: $(cat /tmp/tick.a), list changed at $C" || bad "the service that left: $(cat /tmp/tick.a), list changed at $C"; want "the one that stayed" 'end=open' "$(cat /tmp/dl.a)"
echo "== a command of the network part that never returns"
r 'mkdir -p /tmp/hangs; printf "#!/bin/sh\nexec sleep 100000\n" > /tmp/hangs/nft; chmod 755 /tmp/hangs/nft'
want "blocking meanwhile" 'access: blocked, opened and blocked in [0-9]{1,3} ms' "$(r "$P hung 1" 2>/dev/null)"
r 'rm -r /tmp/hangs; killall sleep'
echo "== missing table"
r 'nft delete table inet oc_office'; want "block without a table" '^access: blocked' "$(r "$P block 1; $P state 1" 2>/dev/null)"
want "open without a table" '^error' "$(r "$P open 1" 2>/dev/null)"
want "inspect without a table" 'complete: false' "$(r "$P inspect 1" 2>/dev/null)"
r "$P ensure 1; $P ensure 2"; want "made again, closed" 'access: blocked' "$(r "$P state 1" 2>/dev/null)"
wan "gate" "$T"; echo "DONE fails=$FAILS"
