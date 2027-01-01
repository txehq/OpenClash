#!/bin/bash
# limits-lib.sh: sourced by limits.sh and limits-large.sh
L="python3 /lab/load.py"
begin() {
   cores_up 60
   # Instance 1 makes its rules again when the WAN's IPv6 comes up, about 20 s after the boot. Until it has,
   # the LAN has no way out, with or without an office network.
   at_rest
   # a made-up internet behind another WAN, which can hold many connections; qemu's own cannot
   ip netns add inet; ip link add vinet type veth peer name eth0 netns inet; ip link set vinet master ocbrB up
   ip -n inet link set lo up; ip -n inet link set eth0 up; ip -n inet addr add 198.51.100.254/24 dev eth0
   ip -n inet route add local 192.0.2.0/24 dev lo; ip -n inet addr add 192.0.2.254/32 dev lo; ip -n inet route add default via 198.51.100.1
   ip -n inet route change 198.51.100.0/24 dev eth0 src 192.0.2.254 # the echo answers from there
   ns inet $L serve 9200 & ns ocA $L serve 9200 & ns inet $L socks 192.0.2.252 1080 &
   r 'ip addr add 198.51.100.1/24 dev eth2; ip route replace default via 198.51.100.254 dev eth2
   for n in 11 12; do sed -i "1a routing-mark: $((0x14000 + n - 10))" /etc/openclash_$n/e.yaml; sed -i "s/^proxies:.*/&\n- {name: far, type: socks5, server: 192.0.2.252, port: 1080, udp: true}/; s/^- IP-CIDR,192.0.2.250\/32,DIRECT/&\n- IP-CIDR,192.0.2.253\/32,far\n- IP-CIDR,192.0.2.0\/24,DIRECT/" /etc/openclash_$n/e.yaml; done; kill -9 $(for p in $(pidof clash); do tr "\0" " " < /proc/$p/cmdline | grep -q "openclash_1[12] " && echo $p; done)'
   sleep 3; cores_up 60
}
table() { r "cat /proc/sys/net/netfilter/nf_conntrack_count"; }
full() { r 'dmesg | grep -c "table full"'; }
size() { # size <entries>: of the table, and networks that know it
   r "echo $1 > /proc/sys/net/netfilter/nf_conntrack_max; for s in $ALL; do $P ensure \$s; $P open \$s; done" 2>/dev/null; }
probes() { rm -f /tmp/stop.p; 
   DNS=10.0.0.1:7874 ns ocA $L probe /tmp/stop.p whoami.test > /tmp/p.lan & PP="$!"; ns e2 $L probe /tmp/stop.p 192.0.2.2:9200 > /tmp/p.e2 & PP="$PP $!"; }
probed() { # probed <label> [no e2]: nothing failed
   touch /tmp/stop.p; wait $PP; want "$1: new connections of the LAN client" 'new=[0-9]{2,} failed=0 ' "$(cat /tmp/p.lan)"
   [ -n "${2:-}" ] || want "$1: new connections of engineer 2" 'new=[0-9]{2,} failed=0 ' "$(cat /tmp/p.e2)"; }
