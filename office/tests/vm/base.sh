#!/bin/bash
# Sourced by run.sh: the harness of luci-app-openclash/tests/vm with a state directory and
# container names of its own, so that it can run next to that harness. Its up.sh uses fixed
# container names, which a second run on the same host would remove; so the same steps are
# done here under other names, with its scripts and its pins.
OCVM_DIR=${OCVM_DIR:-$HOME/oc-vm-office}
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
. "$HERE/../../../luci-app-openclash/tests/vm/common-host.sh"
NAME=${OC_OFFICE_VM:-oc-office-vm}

# names <pins>: the packages in it
names() { grep -oE ' [^ _]+_[^ ]+\.ipk ' "$1" | cut -d_ -f1 | sort -u; }

# fetch <pins>: every file of a pins list, checked by sha256
fetch() {
   # shellcheck disable=SC2016
   grep -E '^[0-9a-f]{64} ' "$1" | xargs -P 8 -L 1 sh -c '
      f="$0/dl/$2"; echo "$1  $f" | sha256sum -c --status 2>/dev/null && exit 0
      curl -fsSL --retry 5 --retry-all-errors --connect-timeout 15 -o "$f.part" "$3" 2>"$f.err" && echo "$1  $f.part" | sha256sum -c --status && mv "$f.part" "$f" && rm -f "$f.err" ||
         { echo "download failed or sha256 differs: $2: $(cat "$f.err") $(ls -l "$f.part" 2>&1)"; rm -f "$f.part" "$f.err"; exit 255; }' "$OCVM_DIR" 2>/dev/null
}

ensure_base() {
   [ -c /dev/kvm ] || { echo "need docker and /dev/kvm"; return 1; }
   mkdir -p "$OCVM_DIR/dl"
   created "dir $OCVM_DIR"
   if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
      docker run --name "$NAME-provision" --label "$LABEL" -v "$VMD/inside/provision.sh:/provision.sh:ro" \
         "$BASE_IMAGE" sh /provision.sh > "$OCVM_DIR/provision.log" 2>&1 || { tail -20 "$OCVM_DIR/provision.log"; return 1; }
      docker commit "$NAME-provision" "$IMAGE" >/dev/null && docker rm "$NAME-provision" >/dev/null
      created "image $IMAGE"
   fi
   [ -f "$OCVM_DIR/id_vm" ] || docker run --rm -v "$OCVM_DIR:/state" "$IMAGE" ssh-keygen -q -t ed25519 -N '' -C oc-vm -f /state/id_vm
   # A release's package feed is rebuilt in place, which makes the repository's pins stale.
   # The package lines then come from the feed's index, by the harness's own pkgs.sh, into a
   # pins file of this directory; the image, stock OpenClash and the core stay as pinned.
   local pins=$OCVM_DIR/pins
   # a package that came to the list since then: everything is made again
   if [ -f "$pins" ] && [ -n "$(comm -23 <(names "$VMD/pins") <(names "$pins"))" ]; then
      rm -f "$pins" # the images belong to root
      docker run --rm -v "$OCVM_DIR:/state" "$IMAGE" rm -f /state/base/owrt-stock.img /state/base/office-network.img
   fi
   if [ ! -f "$pins" ]; then
      if fetch "$VMD/pins"; then cp "$VMD/pins" "$pins"
      else
         echo "the repository's package pins are stale: reading the feed's index"
         grep -vE '^[0-9a-f]{64} [^ ]+\.ipk https://downloads\.openwrt\.org/' "$VMD/pins" > "$pins.part"
         fetch "$pins.part" && vmc "$NAME-pkgs" || return 1
         docker exec "$NAME-pkgs" bash /src/vm/inside/pkgs.sh > "$pins.new" 2> "$OCVM_DIR/pkgs.log"; local prc=$?
         docker rm -f "$NAME-pkgs" >/dev/null
         [ "$prc" = 0 ] && [ -s "$pins.new" ] || { tail -20 "$OCVM_DIR/pkgs.log"; return 1; }
         grep -E '^[0-9a-f]{64} ' "$pins.new" >> "$pins.part"; rm -f "$pins.new"
         mv "$pins.part" "$pins"
      fi
   fi
   fetch "$pins" || return 1
   [ -f "$OCVM_DIR/base/owrt-stock.img" ] && return 0
   vmc "$NAME-base" -v "$pins:/src/vm/pins:ro" || return 1
   docker exec "$NAME-base" bash /src/vm/inside/build-base.sh > "$OCVM_DIR/build-base.log" 2>&1
   local rc=$?
   docker rm -f "$NAME-base" >/dev/null
   [ "$rc" = 0 ] || { tail -20 "$OCVM_DIR/build-base.log"; return 1; }
}
