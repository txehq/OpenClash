#!/bin/bash
# up.sh [--rebuild] [--pkgs]: build the OpenWrt test setup of TXE-12963 on this host (remote-dev):
# the test host image (pinned Debian, qemu), every download of ./pins checked by sha256, the
# VM's ssh key, and the stock image $OCVM_DIR/base/owrt-stock.img (OpenWrt 24.10.3, stock
# OpenClash 0.48.002, instance 1 on a.yaml). Idempotent: what exists and checks out is kept.
#   --rebuild  build the stock image again
#   --pkgs     print the pins lines of the OpenWrt packages anew (from the live 24.10.3 feeds)
# down.sh removes what this created. Nothing on the host changes outside $OCVM_DIR, the
# containers labelled oc-vm=$OCVM_DIR and the images listed in $OCVM_DIR/.created.
set -euo pipefail
. "$(dirname "$0")/common-host.sh"
REBUILD=0 PKGS=0
for a in "$@"; do case "$a" in --rebuild) REBUILD=1 ;; --pkgs) PKGS=1 ;; *) echo "usage: up.sh [--rebuild] [--pkgs]"; exit 2 ;; esac; done
command -v docker >/dev/null && [ -c /dev/kvm ] && [ -c /dev/net/tun ] || { echo "need docker, /dev/kvm and /dev/net/tun"; exit 1; }

if [ -e "$OCVM_DIR" ] && [ ! -f "$OCVM_DIR/.created" ]; then
   echo "$OCVM_DIR exists and was not made by up.sh: set OCVM_DIR to another directory"; exit 1
fi
mkdir -p "$OCVM_DIR/dl"
created "dir $OCVM_DIR"

for img in "$BASE_IMAGE" "$APK_IMAGE"; do
   if ! docker image inspect "$img" >/dev/null 2>&1; then
      docker pull -q "$img" >/dev/null
      created "image $img"
   fi
done
if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
   echo "== test host image $IMAGE"
   rmc "$OC_VM_PREFIX-provision"
   docker run --name "$OC_VM_PREFIX-provision" --label "$LABEL" -v "$VMD/inside/provision.sh:/provision.sh:ro" \
      "$BASE_IMAGE" sh /provision.sh > "$OCVM_DIR/provision.log" 2>&1 || { tail -20 "$OCVM_DIR/provision.log"; exit 1; }
   docker commit "$OC_VM_PREFIX-provision" "$IMAGE" >/dev/null
   rmc "$OC_VM_PREFIX-provision"
   created "image $IMAGE"
fi

echo "== downloads (./pins)"
fetch_pins "$VMD/pins" || exit 1

if [ ! -f "$OCVM_DIR/id_vm" ]; then
   docker run --rm -v "$OCVM_DIR:/state" "$IMAGE" ssh-keygen -q -t ed25519 -N '' -C oc-vm -f /state/id_vm
fi

if [ "$PKGS" = 1 ]; then
   rmc "$OC_VM_PREFIX-pkgs"
   vmc "$OC_VM_PREFIX-pkgs"
   docker exec "$OC_VM_PREFIX-pkgs" bash /src/vm/inside/pkgs.sh; rc=$?
   rmc "$OC_VM_PREFIX-pkgs"
   exit $rc
fi

if [ "$REBUILD" = 1 ] || [ ! -f "$OCVM_DIR/base/owrt-stock.img" ]; then
   echo "== stock image"
   rmc "$OC_VM_PREFIX-build"
   vmc "$OC_VM_PREFIX-build"
   rc=0; docker exec "$OC_VM_PREFIX-build" bash /src/vm/inside/build-base.sh 2>&1 | tee "$OCVM_DIR/build-base.log" || rc=$?
   rmc "$OC_VM_PREFIX-build"
   [ "$rc" = 0 ] && [ -f "$OCVM_DIR/base/owrt-stock.img" ] || { echo "stock image build failed"; exit 1; }
fi
echo "ready: $OCVM_DIR/base/owrt-stock.img; run: $(dirname "$0")/run.sh <package.ipk>"
