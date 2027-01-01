#!/bin/bash
# build-package.sh <output directory>: build openclash-office_*_x86_64.ipk with the OpenWrt
# 24.10.3 SDK and check what is in it. Needs Go (the version of go.mod or later), curl, zstd
# and the SDK's usual tools (make, gcc, patch, python3, gawk, unzip, rsync, file) on PATH. The SDK is
# comes from $SDK_MIRROR (default: the first fast one of a list) and is checked by sha256. It is
# unpacked into $SDK_DIR (default: a temporary directory) and used again when it is there.
set -euo pipefail
OUT=$(mkdir -p "$1" && cd "$1" && pwd)
SRC=$(cd "$(dirname "$0")/.." && pwd)
SDK=openwrt-sdk-24.10.3-x86-64_gcc-13.3.0_musl.Linux-x86_64
SDK_SHA256=5e189d938c2320c4c86a9565133970436a7ddf684ef8d01ee1c18c561c4ed643
SDK_DIR=${SDK_DIR:-$(mktemp -d)}
if [ ! -d "$SDK_DIR/$SDK" ]; then
   for mirror in ${SDK_MIRROR:-https://downloads.openwrt.org https://mirror.accum.se/mirror/openwrt.org https://ftp.snt.utwente.nl/pub/software/openwrt https://mirrors.pku.edu.cn/openwrt}; do
      echo "the SDK from $mirror"
      # under 2 MB/s for 15 seconds: the next one
      curl -fSL --no-progress-meter --connect-timeout 15 --speed-limit 2000000 --speed-time 15 -o "$SDK_DIR/sdk.tar.zst" \
         "$mirror/releases/24.10.3/targets/x86/64/$SDK.tar.zst" &&
         echo "$SDK_SHA256  $SDK_DIR/sdk.tar.zst" | sha256sum -c - && break
      rm -f "$SDK_DIR/sdk.tar.zst"
   done
   [ -f "$SDK_DIR/sdk.tar.zst" ] || { echo "no mirror gave the SDK"; exit 1; }
   tar -C "$SDK_DIR" --zstd -xf "$SDK_DIR/sdk.tar.zst"
   rm "$SDK_DIR/sdk.tar.zst"
fi
cd "$SDK_DIR/$SDK"
rm -rf package/openclash-office bin/packages
cp -r "$SRC" package/openclash-office
[ -f .config ] || make defconfig V=s > "$OUT/defconfig.log" 2>&1 || { tail -20 "$OUT/defconfig.log"; exit 1; }
make package/openclash-office/compile V=s > "$OUT/build.log" 2>&1 || { tail -40 "$OUT/build.log"; exit 1; }
PKG=$(find bin/packages -name 'openclash-office_*_x86_64.ipk')
[ -f "$PKG" ] || { echo "no package was built"; tail -40 "$OUT/build.log"; exit 1; }

# what is in it: exactly these files, nothing for tests, and no uci-defaults (they would
# commit an administrator's pending changes)
T=$(mktemp -d)
tar -xzf "$PKG" -C "$T"
mkdir "$T/root" "$T/control"
tar -xzf "$T/data.tar.gz" -C "$T/root"
tar -xzf "$T/control.tar.gz" -C "$T/control"
(cd "$T/root" && find . -type f -printf '%m %P\n' | sort -k2) > "$T/files"
diff - "$T/files" <<'EOT' || { echo "the package holds other files than it should"; exit 1; }
600 etc/config/oc-office
755 etc/init.d/oc-office
644 lib/upgrade/keep.d/openclash-office
644 usr/lib/lua/luci/openclash_office.lua
755 usr/sbin/oc-office
755 usr/sbin/oc-officed
755 usr/sbin/oc-portal
644 usr/share/luci/menu.d/openclash-office.json
644 usr/share/rpcd/acl.d/openclash-office.json
644 www/luci-static/resources/openclash-office/common.js
644 www/luci-static/resources/view/openclash-office/company-rules.js
644 www/luci-static/resources/view/openclash-office/control.js
644 www/luci-static/resources/view/openclash-office/engineers.js
644 www/luci-static/resources/view/openclash-office/reload.js
EOT
grep -q '^Require-User: ocportal:ocportal$' "$T/control/control" || { echo "no user ocportal"; exit 1; }
# the pretend router is for tests only and must not be in the daemon
if go version -m -v "$T/root/usr/sbin/oc-officed" >/dev/null && grep -aq 'internal/backend/fake' "$T/root/usr/sbin/oc-officed"; then
   echo "oc-officed holds the fake router"; exit 1
fi
for f in prerm-pkg postrm-pkg; do [ -s "$T/control/$f" ] || [ -s "$T/control/${f%-pkg}" ] || { echo "no $f"; exit 1; }; done
cp "$PKG" "$OUT/"
ls -l "$OUT"/*.ipk
