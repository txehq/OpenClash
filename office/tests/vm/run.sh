#!/bin/bash
# run.sh [--keep] <openclash-office_*.ipk> <oc-officed-fake> <netctl>: the package on an OpenWrt 24.10.3
# VM (inside.sh), on a Linux host with Docker and /dev/kvm. It never touches a real router or
# the network of the host: the VM, its clients and its test exits are in one container.
#   OCVM_DIR       state directory (default ~/oc-vm-office); the first run builds the image
#   OC_OFFICE_VM   container name (default oc-office-vm)
# Exit 0: every check passed. The log is $OCVM_DIR/runs/<time>.log. --keep leaves the VM.
# To remove everything: docker rm -f the container, then the state directory.
set -uo pipefail
. "$(dirname "$0")/base.sh"
KEEP=0
[ "${1:-}" = --keep ] && { KEEP=1; shift; }
[ $# = 3 ] && [ -f "$1" ] && [ -f "$2" ] && [ -f "$3" ] || { echo "usage: run.sh [--keep] <package.ipk> <oc-officed-fake> <netctl>"; exit 2; }
ensure_base || { echo "the base image could not be made"; exit 1; }
docker rm -f "$NAME" >/dev/null 2>&1
vmc "$NAME" -v "$HERE:/office:ro" || exit 1
cp "$1" "$OCVM_DIR/work/$NAME/office.ipk" && cp "$2" "$OCVM_DIR/work/$NAME/fake" && cp "$3" "$OCVM_DIR/work/$NAME/netctl" || exit 1
mkdir -p "$OCVM_DIR/runs"
LOG=$OCVM_DIR/runs/$(date -u +%Y%m%dT%H%M%SZ).log
echo "package $(basename "$1") sha256 $(sha256sum < "$1" | cut -d' ' -f1)" | tee "$LOG"
docker exec "$NAME" bash /office/inside.sh /work/office.ipk /work/fake 2>&1 | tee -a "$LOG"
rc=${PIPESTATUS[0]}
[ "$KEEP" = 1 ] || docker rm -f "$NAME" >/dev/null
[ "$rc" = 0 ] && grep -q '^DONE fails=0$' "$LOG" && ! grep -q '^FAIL' "$LOG" && echo "RUN PASS ($LOG)" || { echo "RUN FAIL ($LOG)"; exit 1; }
