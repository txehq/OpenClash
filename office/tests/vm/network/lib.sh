#!/bin/bash
# lib.sh: sourced by the scenarios of network.sh, in the test container.
# r <cmd>: run on the router, over the LAN
r() {
   ip netns exec ocA ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
      -o ConnectTimeout=5 -o ServerAliveInterval=5 -i /state/id_vm root@10.0.0.1 "$@"
}
# tagged <netns> <vlan> <addr/len> <gw>: a client with a tagged interface on the LAN port
tagged() {
   local ns=$1 vid=$2
   ip netns add "$ns" 2>/dev/null || return 0
   ip link add "v$ns" type veth peer name trunk netns "$ns"
   ip link set "v$ns" master ocbrA up
   ip -n "$ns" link set lo up; ip -n "$ns" link set trunk up
   ip -n "$ns" link add link trunk name eth0 type vlan id "$vid"
   ip -n "$ns" link set eth0 up
   [ -z "${3:-}" ] || { ip -n "$ns" addr add "$3" dev eth0; ip -n "$ns" route add default via "$4"; }
}
ns() { local n=$1; shift; ip netns exec "$n" "$@"; }

E="python3 /lab/eng.py"
P="/tmp/netctl"
FAILS=0
ok() { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAILS=$((FAILS + 1)); }
want() { # want <what> <expected regex> <got>
   if echo "$3" | grep -qE "$2"; then ok "$1: $3"; else bad "$1: '$3', wanted $2"; fi
}
cores_up() { # cores_up <seconds>
   for _ in $(seq 1 "$1"); do
      [ "$(r 'for p in 20016 20026; do curl -s -m 2 -o /dev/null -w "%{http_code} " http://127.0.0.1:$p/version; done' 2>/dev/null)" = "200 200 " ] && return 0
      sleep 1
   done
   echo "cores not up"; return 1
}
put() { r 'cat > /tmp/netctl; chmod 755 /tmp/netctl' < /work/netctl; }
install() { put; r "$P ensure 1 && $P ensure 2 && $P office 10.0.0.100 tcp 8088"; }
snap() { # the router as text; counters and ages are left out
   r 'echo "== nft"; nft -s list ruleset; echo "== routes"; ip -4 route show table all | sort; ip -6 route show table all | sed "s/expires [0-9]*sec//" | sort
      echo "== rules"; ip rule; ip -6 rule; echo "== links"; ip -o addr show | sed "s/valid_lft.*//"; bridge vlan 2>/dev/null; cat /sys/class/net/br-lan/bridge/vlan_filtering
      echo "== uci"; uci show; uci changes; echo "== services"; ubus call service list | grep -c "\"running\""; ls /etc/init.d /etc/rc.d
      echo "== processes"; for p in clash dnsmasq netifd procd rpcd uhttpd; do for i in $(pidof $p); do echo "$p $i $(cut -d" " -f22 /proc/$i/stat)"; done; done | sort
      echo "== files"; find /etc /usr /lib /www -xdev -type f ! -path "/etc/openclash*/cache.db" ! -path "/etc/openclash*/history/*" | sort | xargs md5sum; find /usr/share/nftables.d /var/run/oc-office 2>/dev/null' > "$1"
}
clients() {
   tagged e1 401 10.40.1.50/24 10.40.1.1; tagged e2 402 10.40.2.50/24 10.40.2.1
   for p in 8088 8089; do ip netns exec ocA python3 -m http.server $p --bind 10.0.0.100 >/dev/null 2>&1 & done
   sleep 1
}
start_load() { # start_load <ns...>: a stream and a hammer of each
   local n; rm -f /tmp/stop.*
   for n in "$@"; do
      ns $n $E stream /tmp/stop.stream > /tmp/stream.$n & ns $n $E hammer /tmp/stop.hammer > /tmp/hammer.$n 2>&1 &
   done
   sleep 3; T0=$(date +%s); export T0
}
stop_load() { touch /tmp/stop.stream /tmp/stop.hammer; sleep 1.5; for n in "$@"; do echo "$n $(cat /tmp/stream.$n) $(cat /tmp/hammer.$n)"; done; }
streams_ok() { # every stream open, no TCP gap over <s>
   local n l; for n in "${@:2}"; do l=$(cat /tmp/stream.$n); echo "$l" | awk -v m="$1" '{ for (i = 1; i <= NF; i++) if ($i ~ /^gap=/ && !g) { g = 1; split($i, a, "=") } exit !(/end=open/ && a[2] <= m) }' && ok "$n: $l" || bad "$n: $l"; done
}
wan() { # wan <label> [since]: no leak on the WAN port since then
   sleep 1; local o; o=$(python3 /lab/wan.py /work/wan.pcap "${2:-0}"); echo "$o" | head -12
   if echo "$o" | grep -qx 'leaks: 0'; then ok "$1: $(echo "$o" | head -1), no leak"; else bad "$1: $(echo "$o" | grep -E 'LEAK|router:' | head -4 | tr '\n' ';')"; fi
}

at_rest() { # instance 1's watchdog adds the WAN's address to its own list about a minute after the boot
   # and it makes its rules again after the fw4 reload that wan6 causes when it comes up
   for _ in $(seq 1 45); do r 'grep -q "Firewall Reload Successful" /tmp/openclash.log' && break; sleep 2; done
   for _ in $(seq 1 45); do r 'nft list set inet fw4 localnetwork' | grep -q 203.0.113 && break; sleep 2; done
   for _ in $(seq 1 10); do snap /tmp/s0; sleep 4; snap /tmp/s0b; cmp -s /tmp/s0 /tmp/s0b && break; done
   cmp -s /tmp/s0 /tmp/s0b && ok "the router is at rest" || bad "not at rest: $(diff /tmp/s0 /tmp/s0b | head -5)"
}
inst1() { # instance 1 never saw an engineer
   local n; n=$(r 'grep -c "10\.40\.[12]\." /tmp/openclash.log')
   [ "$n" = 0 ] && ok "$1: instance 1 never saw an engineer" || bad "$1: instance 1 served an engineer $n times: $(r 'grep "10\.40\.[12]\." /tmp/openclash.log | tail -2')"
}
