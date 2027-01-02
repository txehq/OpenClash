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
# and the VM's memory plus OC_VM_ROOM MiB
OC_VM_CPUS=${OC_VM_CPUS:-2}
OC_VM_MEM=${OC_VM_MEM:-1024}
OC_VM_ROOM=${OC_VM_ROOM:-512}

created() { grep -qxF "$1" "$OCVM_DIR/.created" 2>/dev/null || echo "$1" >> "$OCVM_DIR/.created"; }

# fetch_pins <pins file>: every download it lists, in $OCVM_DIR/dl, checked by sha256. Succeeds only
# when it read the list and verified every line of it. Callers use "|| exit", which turns "set -e"
# off in here: each step that can fail says so itself
fetch_pins() {
   local list n=0 all=0 sum file url more f got
   list=$(cat "$1") || { echo "cannot read the pins $1"; return 1; }
   while read -r sum file url more; do
      case "$sum" in ''|'#'*) continue ;; esac
      all=$((all + 1))
      [[ "$sum" =~ ^[0-9a-f]{64}$ && "$file" != */* && "$url" == https://* && -z "$more" ]] || { echo "not a pin: $sum $file $url"; return 1; }
      f="$OCVM_DIR/dl/$file"
      if [ -f "$f" ] && got=$(sha256sum < "$f") && [ "${got%% *}" = "$sum" ]; then n=$((n + 1)); continue; fi
      # a transfer that stalls is tried again like one that fails
      curl -fsSL --retry 8 --retry-all-errors --retry-delay 2 --speed-limit 1000 --speed-time 20 -o "$f.part" "$url" || { echo "download failed: $url"; return 1; }
      got=$(sha256sum < "$f.part") || { echo "cannot read $f.part"; return 1; }
      if [ "${got%% *}" != "$sum" ]; then echo "sha256 mismatch: $file: got ${got%% *}, pinned $sum"; rm -f "$f.part"; return 1; fi
      mv "$f.part" "$f" || { echo "cannot put $file in place"; return 1; }
      n=$((n + 1))
   done <<< "$list"
   [ "$all" -gt 0 ] && [ "$n" = "$all" ] || { echo "$n of $all pins of $1 verified"; return 1; }
   echo "$n files, every sha256 as pinned"
}

# rmc <name>: remove a container of this setup; refuses one that another state directory made
rmc() {
   local l; l=$(docker inspect -f '{{index .Config.Labels "oc-vm"}}' "$1" 2>/dev/null) || return 0
   [ "$l" = "$OCVM_DIR" ] || { echo "container $1 belongs to '$l', not to $OCVM_DIR: set another OC_VM_PREFIX" >&2; return 1; }
   docker rm -f "$1" >/dev/null
}

# vmc <name> [docker run options...]: start a test container (detached, kept running).
# NET_ADMIN, SYS_ADMIN and no AppArmor profile: "ip netns" mounts /run/netns in the container
vmc() {
   local name=$1; shift
   mkdir -p "$OCVM_DIR/work/$name"
   docker run -d --name "$name" --label "$LABEL" --init --hostname "$name" \
      --device /dev/kvm --device /dev/net/tun --cap-add NET_ADMIN --cap-add SYS_ADMIN \
      --security-opt apparmor=unconfined \
      --cpus "$(awk -v c="$OC_VM_CPUS" 'BEGIN { print c * 0.75 }')" --memory "$((OC_VM_MEM + OC_VM_ROOM))m" \
      -e OC_VM_CPUS="$OC_VM_CPUS" -e OC_VM_MEM="$OC_VM_MEM" \
      -v "$SRC:/src:ro" -v "$OCVM_DIR:/state" -v "$OCVM_DIR/work/$name:/work" \
      "$@" "$IMAGE" sleep infinity >/dev/null
}
