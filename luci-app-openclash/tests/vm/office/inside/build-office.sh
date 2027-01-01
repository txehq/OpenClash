#!/bin/bash
# build-office.sh: /state/base/owrt-office.img, the stock test image turned into the made-up office
# router (TXE-13741, ../router/setup.sh), rebooted once and checked. Run by ../../office-up.sh.
set -euo pipefail
. /src/vm/office/inside/lib.sh
IMG=/work/office.img
office_net_up
cp --sparse=always /state/base/owrt-stock.img "$IMG"
boot "$IMG"
vm "mkdir -p /tmp/office /tmp/pkgs"
tar -cf - -C "$OFF/router" . | vm "tar -xf - -C /tmp/office"
vm "cat > /tmp/office/mosdns.zip" < /state/dl/mosdns-linux-amd64-v5.3.4.zip
for f in $(awk '$2 ~ /\.ipk$/ && $2 !~ /^luci-app-openclash/ { print $2 }' "$OFF/pins"); do vm "cat > /tmp/pkgs/$f" < "/state/dl/$f"; done
vm "opkg install /tmp/pkgs/*.ipk > /tmp/pkgs.log 2>&1 || { cat /tmp/pkgs.log; exit 1; }; rm -rf /tmp/pkgs"
vm "sh /tmp/office/setup.sh"
halt "$IMG"
boot "$IMG"
office_ready 240 || { vm "logread | tail -40; tail -20 /tmp/openclash.log; ip addr; netstat -lntup"; exit 1; }
core_ready 1
halt "$IMG"
cp --sparse=always "$IMG" /state/base/owrt-office.img.tmp && mv /state/base/owrt-office.img.tmp /state/base/owrt-office.img
rm -f "$IMG" "$IMG".*
echo "built /state/base/owrt-office.img"
