#!/bin/bash
# The client networks of the test VM, inside the test container (its own network namespace):
#   ocbrA <- tap ocTapA (VM eth0, lan 10.0.0.1)   + netns ocA (client 10.0.0.100)
#   ocbrB <- tap ocTapB (VM eth2, lanb 10.40.0.1) + netns ocB (client 10.40.0.100)
# The bridges carry no address of the container.
set -euo pipefail
for X in A B; do
  ip link show ocbr$X >/dev/null 2>&1 || { ip link add ocbr$X type bridge; ip link set ocbr$X up; }
  ip link show ocTap$X >/dev/null 2>&1 || { ip tuntap add ocTap$X mode tap; ip link set ocTap$X master ocbr$X up; }
  if ! ip netns list | grep -qw oc$X; then
    ip netns add oc$X
    ip link add ocv$X type veth peer name eth0 netns oc$X
    ip link set ocv$X master ocbr$X up
  fi
done
ip -n ocA addr replace 10.0.0.100/24 dev eth0
ip -n ocB addr replace 10.40.0.100/24 dev eth0
for X in A B; do
  ip -n oc$X link set lo up; ip -n oc$X link set eth0 up
done
ip -n ocA route replace default via 10.0.0.1
ip -n ocB route replace default via 10.40.0.1
mkdir -p /etc/netns/ocA /etc/netns/ocB
echo "nameserver 10.0.0.1" > /etc/netns/ocA/resolv.conf
echo "nameserver 10.40.0.1" > /etc/netns/ocB/resolv.conf
echo "net-up done"
