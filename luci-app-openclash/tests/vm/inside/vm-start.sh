#!/bin/bash
# vm-start.sh <img>: boot the OpenWrt test VM headless, in the background; its console log is
# <img>.console. NIC0 eth0 = lan (tap A), NIC1 eth1 = wan (qemu user network: ssh on
# 127.0.0.1:2222, LuCI on 127.0.0.1:8081, the core's dashboard port 9090 on 127.0.0.1:9090, all
# inside the container; and 127.0.0.1:7087 is the port 7087 of its WAN address), NIC2 eth2 = lanb (tap B). With OC_VM_WANDUMP=<path>, qemu writes the first
# 256 bytes of every frame of the WAN port to <path>.<time>.pcap, a file for each start.
set -euo pipefail
IMG=$1
DUMP=()
[ -z "${OC_VM_WANDUMP:-}" ] || DUMP=(-object "filter-dump,id=wandump,netdev=wan,maxlen=256,file=$OC_VM_WANDUMP.$(date +%s).pcap")
qemu-system-x86_64 -enable-kvm -cpu host -smp "${OC_VM_CPUS:-2}" -m "${OC_VM_MEM:-1024}" \
  -drive file="$IMG",format=raw,if=virtio \
  -netdev tap,id=lana,ifname=ocTapA,script=no,downscript=no -device virtio-net-pci,netdev=lana,mac=52:54:00:0c:00:0a \
  -netdev user,id=wan,hostfwd=tcp:127.0.0.1:2222-:22,hostfwd=tcp:127.0.0.1:8081-:80,hostfwd=tcp:127.0.0.1:9090-:9090,hostfwd=tcp:127.0.0.1:7087-:7087 \
  -device virtio-net-pci,netdev=wan,mac=52:54:00:0c:00:01 "${DUMP[@]}" \
  -netdev tap,id=lanb,ifname=ocTapB,script=no,downscript=no -device virtio-net-pci,netdev=lanb,mac=52:54:00:0c:00:0b \
  -serial file:"$IMG.console" -display none -pidfile "$IMG.pid" -daemonize
