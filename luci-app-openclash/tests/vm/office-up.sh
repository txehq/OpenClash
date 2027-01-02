#!/bin/bash
# office-up.sh [--rebuild]: build the made-up office network's image (TXE-13741, README.md "The
# office network") on top of up.sh's setup, which it runs first. Idempotent. down.sh removes it all.
set -euo pipefail
. "$(dirname "$0")/common-host.sh"
case "${1:-}" in ''|--rebuild) ;; *) echo "usage: office-up.sh [--rebuild]"; exit 2 ;; esac
"$VMD/up.sh"
echo "== downloads (office/pins, pins-wireguard)"
fetch_pins "$VMD/office/pins" || exit 1
fetch_pins "$VMD/office/pins-wireguard" || exit 1
if [ "${1:-}" = --rebuild ] || [ ! -f "$OCVM_DIR/base/owrt-office.img" ]; then
   echo "== office image"
   rmc "$OC_VM_PREFIX-office-build"
   vmc "$OC_VM_PREFIX-office-build"
   rc=0; docker exec "$OC_VM_PREFIX-office-build" bash /src/vm/office/inside/build-office.sh 2>&1 | tee "$OCVM_DIR/build-office.log" || rc=$?
   rmc "$OC_VM_PREFIX-office-build"
   [ "$rc" = 0 ] || { echo "office image build failed"; exit 1; }
fi
echo "ready: $OCVM_DIR/base/owrt-office.img; run: $VMD/office.sh"
