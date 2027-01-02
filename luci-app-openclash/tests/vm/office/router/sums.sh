#!/bin/sh
# sums.sh [settings]: on the router: prints the settings and files of all instances, the files of the package,
# the boot links and what opkg knows, to compare before and after. settings: only the first and the links,
# and without config/firewall, whose bytes an old package's scripts change, and not its content, which the
# office compares
cd /etc || exit 1
# .uci-: what uci was writing when the power failed
{ find config -type f ! -name '.*.uci-*'; find openclash openclash_[1-9]* -type f ! -name 'cache.db*' ! -path '*/history/*' 2>/dev/null; } | sort | tr '\n' '\0' | xargs -0 sha256sum | { [ "$1" = settings ] && grep -v ' config/firewall$' || cat; }
ls rc.d | grep openclash
[ "$1" != settings ] || exit 0
grep -v '^/etc/openclash/\|^/etc/config/\|^/etc/uci-defaults/' /usr/lib/opkg/info/luci-app-openclash.list | sort | tr '\n' '\0' | xargs -0 md5sum 2>/dev/null
# an opkg that is just ending, such as that of the helper's guard, has the lock for a moment
i=0; until s=$(opkg status luci-app-openclash 2>&1) && ! echo "$s" | grep -q 'Could not lock' || [ "$i" -ge 10 ]; do i=$((i + 1)); sleep 1; done
echo "$s" | grep '^Version\|^Status'
grep -c '^Package:' /usr/lib/opkg/status
ls -d /etc/openclash.keep* /etc/uci-defaults/*openclash* 2>/dev/null
true
