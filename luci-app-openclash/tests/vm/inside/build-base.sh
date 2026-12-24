#!/bin/bash
# build-base.sh: the stock test image /state/base/owrt-stock.img (TXE-12963): OpenWrt 24.10.3,
# the pinned packages of ../pins, stock OpenClash 0.48.002 with the pinned mihomo core,
# instance 1 enabled on a.yaml (exit-A) with DNS redirect off, as the test VM of TXE-12019 was.
# Every file comes from /state/dl, checked against ../pins by ../up.sh; the VM fetches nothing.
set -euo pipefail
. /src/vm/inside/common.sh
IMG=/work/owrt-base.img
net_up
prepare-image.sh "$IMG"
boot "$IMG"
vm "rm -rf /tmp/pkgs; mkdir -p /tmp/pkgs"
grep -E '^[0-9a-f]{64} [^ ]+\.ipk https://downloads\.openwrt\.org/' /src/vm/pins | while read -r _ file _; do echo "$file"; done > /work/pkgs.list
tar -cf - -C /state/dl $(cat /work/pkgs.list) | vm "tar -xf - -C /tmp/pkgs"
echo "packages: $(wc -l < /work/pkgs.list)"
vm "opkg remove dnsmasq >/dev/null 2>&1; opkg install /tmp/pkgs/*.ipk > /tmp/pkgs.log 2>&1; rc=\$?; grep -iE -A5 'error|collect' /tmp/pkgs.log; exit \$rc"
vm "cat > /tmp/oc.ipk" < /state/dl/luci-app-openclash_0.48.002_all.ipk
vm "opkg install /tmp/oc.ipk 2>&1 | tail -2; rm -rf /tmp/pkgs /tmp/oc.ipk"
gunzip -c /state/dl/mihomo-linux-amd64-compatible-v1.19.35.gz | vm "mkdir -p /etc/openclash/core; cat > /etc/openclash/core/clash_meta; chmod 755 /etc/openclash/core/clash_meta; /etc/openclash/core/clash_meta -v"
vm "cat > /etc/openclash/config/a.yaml" < "$VMI/a.yaml"
vm "uci set openclash.config.enable=1; uci set openclash.config.config_path=/etc/openclash/config/a.yaml; uci set openclash.config.enable_redirect_dns=0; uci commit openclash; /etc/init.d/openclash restart >/dev/null 2>&1"
for i in $(seq 1 60); do vm "grep -q 'OpenClash Start Successful' /tmp/openclash.log" 2>/dev/null && break; sleep 2; done
vm "opkg status luci-app-openclash | grep Version; pidof clash >/dev/null && echo core-up; tail -3 /tmp/openclash.log"
ok=0
for i in $(seq 1 15); do
   out=$("$VMI/client-test.sh" ocA 7874 stock-base 2>&1)
   grep -q 'http -> exit=127.0.0.2 ' <<< "$out" && { ok=1; break; }; sleep 4
done
echo "$out"
[ "$ok" = 1 ] || { echo "a client of instance 1 does not reach exit-A"; exit 1; }
halt "$IMG"
mkdir -p /state/base
cp --sparse=always "$IMG" /state/base/owrt-stock.img.tmp && mv /state/base/owrt-stock.img.tmp /state/base/owrt-stock.img
rm -f "$IMG" "$IMG".*
sha256sum /state/base/owrt-stock.img
