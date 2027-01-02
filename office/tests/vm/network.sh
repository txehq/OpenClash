#!/bin/bash
# network.sh [--setup] <luci-app-openclash_*.ipk> <netctl> [scenario...]: the engineers' networks on
# the OpenWrt VM. Each scenario of network/ has a VM of its own and they run at the same time.
#   --setup      make the image again that all of them start from: the package, instance 1 with every
#                source, instances 11 and 12 with an exit of their own and external_firewall
#   netctl       go build ./tests/vm/netctl: the real network part without the daemon
#   OCVM_DIR, OC_OFFICE_VM   as for run.sh
# qemu writes every frame of the WAN port to a file, and network/wan.py looks for packets in it that
# an engineer's device sent and no core did. Exit 0: every check passed.
set -uo pipefail
. "$(dirname "$0")/base.sh"
SETUP=0
[ "${1:-}" = --setup ] && { SETUP=1; shift; }
[ $# -ge 2 ] && [ -f "$1" ] && [ -f "$2" ] || { echo "usage: network.sh [--setup] <luci-app-openclash.ipk> <netctl> [scenario...]"; exit 2; }
ensure_base || { echo "the base image could not be made"; exit 1; }
IPK=$1 CTL=$2; shift 2
[ $# -gt 0 ] || set -- reloads core dnsmasq isolation beside-instance-1 reboot gateway-address gate gone steady router limits limits-large offload ways owners
export OC_VM_MEM=2048 OC_VM_CPUS=4
RUN=$OCVM_DIR/runs/$(date -u +%Y%m%dT%H%M%SZ)-network-$$
mkdir -p "$RUN"

start() { # start <scenario> <image>
   local c=$NAME-$1
   docker rm -f "$c" >/dev/null 2>&1
   # the load of a scenario needs more than the harness gives a container
   vmc "$c" -v "$HERE/network:/lab:ro" && docker update --memory 4g --memory-swap 4g "$c" >/dev/null || return 1
   cp "$CTL" "$OCVM_DIR/work/$c/netctl" && cp "$IPK" "$OCVM_DIR/work/$c/oc.ipk" || return 1
   docker exec "$c" bash /lab/vm-up.sh "$2" > "$RUN/$1.up.log" 2>&1
}

IMG=base/office-network.img
if [ "$SETUP" = 1 ] || [ ! -f "$OCVM_DIR/$IMG" ]; then
   start setup base/owrt-stock.img && docker exec "$NAME-setup" bash /lab/setup.sh "/state/$IMG" > "$RUN/setup.log" 2>&1 ||
      { echo "the test router could not be set up"; tail -20 "$RUN/setup.log"; exit 1; }
   docker rm -f "$NAME-setup" >/dev/null
fi
for s in "$@"; do
   (start "$s" "$IMG" && docker exec "$NAME-$s" timeout "${SECS:-300}" bash "/lab/$s.sh" > "$RUN/$s.log" 2>&1
      docker rm -f "$NAME-$s" >/dev/null) &
done
wait
rc=0
for s in "$@"; do
   grep -E '^(PASS|FAIL|note:)' "$RUN/$s.log" | cut -c1-300 | sed "s/^\(PASS\|FAIL\)/\1 [$s]/"
   grep -q '^DONE fails=0$' "$RUN/$s.log" || { echo "FAIL [$s] did not end well, see $RUN/$s.log"; rc=1; }
done
[ "$rc" = 0 ] && echo "NETWORK PASS ($RUN)" || echo "NETWORK FAIL ($RUN)"
exit "$rc"
