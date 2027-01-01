#!/bin/bash
# setup.sh <image to write>: in the test container, on the stock VM. Installs the package, adds
# instances 11 and 12 for two engineers, shuts the VM down and keeps its disk.
. /lab/lib.sh
r 'cat > /tmp/oc.ipk' < /work/oc.ipk
r 'cat > /tmp/setup.sh' < /lab/router-setup.sh
r 'setsid sh /tmp/setup.sh > /tmp/setup.out 2>&1; cat /tmp/setup.out; grep -q "^no rules of 11 and 12" /tmp/setup.out' || { echo "the test router is not as it should be"; exit 1; }
cores_up 90 || exit 1
r 'rm /tmp/oc.ipk; sleep 15; sync; poweroff' 2>/dev/null
for _ in $(seq 1 60); do pgrep qemu >/dev/null || break; sleep 1; done
pgrep qemu >/dev/null && { echo "the VM does not stop"; exit 1; }
cp --sparse=always /work/vm.img "$1.part" && mv "$1.part" "$1"
