#!/bin/sh
# sums.sh: on the router: prints the settings and files of both instances, the files of the package, the
# boot links and what opkg knows, to compare before and after
cd /etc || exit 1
find config openclash openclash_2 -type f ! -name 'cache.db*' ! -path '*/history/*' -exec sha256sum {} + 2>/dev/null | sort -k 2
ls rc.d | grep openclash
grep -v '^/etc/openclash/\|^/etc/config/\|^/etc/uci-defaults/' /usr/lib/opkg/info/luci-app-openclash.list | sort | tr '\n' '\0' | xargs -0 md5sum 2>/dev/null
opkg status luci-app-openclash | grep '^Version'
grep -c '^Package:' /usr/lib/opkg/status
ls -d /etc/openclash.keep* /etc/uci-defaults/*openclash* 2>/dev/null
true
