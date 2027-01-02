#!/bin/bash
# pkgs.sh: list the OpenWrt packages the stock OpenClash setup installs, as lines for ../pins.
# Maintainer tool, run with ../up.sh --pkgs: boots a fresh image with its network, runs
# "opkg update" and installs OCPKGS, then prints every package that was installed with its
# feed URL and the SHA256sum of the feed's index. The build itself never reads a feed index.
set -euo pipefail
. /src/vm/inside/common.sh
OCPKGS="bash dnsmasq-full curl ca-bundle ip-full ruby ruby-yaml kmod-tun kmod-inet-diag unzip kmod-nft-tproxy kmod-nft-connlimit luci-compat luci luci-base tcpdump"
IMG=/work/pkgs.img
net_up
prepare-image.sh "$IMG" >/dev/null
boot "$IMG"
vm "opkg list-installed | cut -d' ' -f1 | sort > /tmp/before; opkg update >/tmp/u.log 2>&1 || { cat /tmp/u.log; exit 1; }; opkg remove dnsmasq >/dev/null 2>&1; opkg install $OCPKGS > /tmp/i.log 2>&1 || { tail /tmp/i.log; exit 1; }; opkg list-installed | cut -d' ' -f1 | sort > /tmp/after"
vm sh -s <<'EOS' | sort -k2
grep -vxFf /tmp/before /tmp/after > /tmp/new
want=$(tr '\n' ' ' < /tmp/new)
while read -r feed name url; do
   [ "$feed" = src/gz ] || continue
   f=/var/opkg-lists/$name
   # the lists are kept gzipped
   if gzip -t "$f" 2>/dev/null; then gzip -dc "$f"; else cat "$f"; fi | awk -v url="$url" -v want="$want" '
      BEGIN { n = split(want, w, " "); for (i = 1; i <= n; i++) W[w[i]] = 1 }
      /^Package: / { p = $2 } /^Filename: / { f = $2 }
      /^SHA256sum: / { if (p in W) print $2, f, url "/" f }'
done < /etc/opkg/distfeeds.conf
EOS
vm "wc -l < /tmp/new" >&2
halt "$IMG"; rm -f "$IMG" "$IMG".*
