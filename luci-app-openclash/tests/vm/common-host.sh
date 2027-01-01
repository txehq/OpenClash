#!/bin/bash
# Settings of the host scripts up.sh, down.sh and run.sh (TXE-12963). They run on remote-dev
# (or any Linux host with Docker and /dev/kvm) from a checkout of this repository, and change
# nothing on the host but what they list in $OCVM_DIR/.created: their state directory, their
# containers (label oc-vm=$OCVM_DIR) and their images.
VMD=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
SRC=$(cd "$VMD/.." && pwd)                     # luci-app-openclash/tests, mounted at /src
OCVM_DIR=${OCVM_DIR:-$HOME/oc-vm}
BASE_IMAGE=debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979
APK_IMAGE=alpine:edge@sha256:2dea97a48e36f00d50cb2bb9dda99384da355affd1e2041e85dcf20321d9cc83
IMAGE=oc-vm-host:$(sha256sum "$VMD/inside/provision.sh" | cut -c1-12)
LABEL="oc-vm=$OCVM_DIR"
# container names start with the state directory's name (default oc-vm), so that setups in
# different directories run side by side
OC_VM_PREFIX=${OC_VM_PREFIX:-$(basename "$OCVM_DIR")}
# each VM: OC_VM_CPUS vCPUs and OC_VM_MEM MiB; its container is capped at 3/4 of the vCPUs
# and the VM's memory plus 512 MiB
OC_VM_CPUS=${OC_VM_CPUS:-2}
OC_VM_MEM=${OC_VM_MEM:-1024}

created() { grep -qxF "$1" "$OCVM_DIR/.created" 2>/dev/null || echo "$1" >> "$OCVM_DIR/.created"; }

# vmc <name> [docker run options...]: start a test container (detached, kept running).
# NET_ADMIN, SYS_ADMIN and no AppArmor profile: "ip netns" mounts /run/netns in the container
vmc() {
   local name=$1; shift
   mkdir -p "$OCVM_DIR/work/$name"
   docker run -d --name "$name" --label "$LABEL" --init --hostname "$name" \
      --device /dev/kvm --device /dev/net/tun --cap-add NET_ADMIN --cap-add SYS_ADMIN \
      --security-opt apparmor=unconfined \
      --cpus "$(awk -v c="$OC_VM_CPUS" 'BEGIN { print c * 0.75 }')" --memory "$((OC_VM_MEM + 512))m" \
      -e OC_VM_CPUS="$OC_VM_CPUS" -e OC_VM_MEM="$OC_VM_MEM" \
      -v "$SRC:/src:ro" -v "$OCVM_DIR:/state" -v "$OCVM_DIR/work/$name:/work" \
      "$@" "$IMAGE" sleep infinity >/dev/null
}
