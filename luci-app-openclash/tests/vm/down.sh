#!/bin/bash
# down.sh: remove what up.sh and run.sh created (TXE-12963), as listed in $OCVM_DIR/.created:
# the containers labelled oc-vm=$OCVM_DIR, the images up.sh pulled or built, and $OCVM_DIR.
# Copy the logs you want to keep out of $OCVM_DIR/runs first.
set -euo pipefail
. "$(dirname "$0")/common-host.sh"
[ -f "$OCVM_DIR/.created" ] || { echo "no setup of up.sh in $OCVM_DIR"; exit 1; }
list=$(cat "$OCVM_DIR/.created")
ids=$(docker ps -aq --filter "label=$LABEL")
[ -z "$ids" ] || docker rm -f $ids >/dev/null
echo "containers removed: $(echo $ids | wc -w)"
# the containers wrote as root: empty the directory from one
img=$(echo "$list" | awk '$1 == "image" { print $2 }' | grep '^oc-vm-host:' | tail -1)
docker image inspect "$img" >/dev/null 2>&1 || img=$BASE_IMAGE
docker run --rm -v "$OCVM_DIR:/state" "$img" find /state -mindepth 1 -delete
rmdir "$OCVM_DIR"
echo "removed $OCVM_DIR"
echo "$list" | awk '$1 == "image" { print $2 }' | tac | while read -r i; do
   docker image rm "$i" >/dev/null && echo "image removed: $i"
done
