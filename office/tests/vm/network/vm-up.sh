#!/bin/bash
# vm-up.sh <image below /state>: in the test container. A VM whose WAN is the documentation network
# 203.0.113.0/24 (qemu's user network, host .2), with every frame of the WAN port written to
# /work/wan.pcap by qemu itself. ssh goes through the LAN client, so that the WAN can go down.
set -uo pipefail
. /src/vm/inside/common.sh
. /lab/lib.sh
IMG=/work/vm.img
net_up
# the cores' exits are beyond the gateway, as real ones are: a core may not reach the gateway's own network
ip addr add 192.0.2.250/32 dev lo; sed 's/"127\.0\.0\.1"/"192.0.2.250"/g' /src/vm/inside/exits.py > /tmp/exits-far.py
setsid python3 /tmp/exits-far.py > /tmp/exits-far.log 2>&1 < /dev/null &
cp --sparse=always "/state/$1" "$IMG"
rm -f /work/wan.pcap
qemu-system-x86_64 -enable-kvm -cpu host -smp "${OC_VM_CPUS:-2}" -m "${OC_VM_MEM:-1024}" \
   -drive file="$IMG",format=raw,if=virtio \
   -netdev tap,id=lana,ifname=ocTapA,script=no,downscript=no -device virtio-net-pci,netdev=lana,mac=52:54:00:0c:00:0a \
   -netdev user,id=wan,net=203.0.113.0/24,host=203.0.113.2,dns=203.0.113.3,hostfwd=tcp:127.0.0.1:2222-:22 \
   -device virtio-net-pci,netdev=wan,mac=52:54:00:0c:00:01 \
   -object filter-dump,id=wandump,netdev=wan,file=/work/wan.pcap \
   -netdev tap,id=lanb,ifname=ocTapB,script=no,downscript=no -device virtio-net-pci,netdev=lanb,mac=52:54:00:0c:00:0b \
   -serial file:"$IMG.console" -display none -pidfile "$IMG.pid" -daemonize
for _ in $(seq 1 60); do r true 2>/dev/null && exit 0; sleep 2; done
echo "the VM does not answer"; exit 1
