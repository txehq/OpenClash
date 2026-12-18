#!/bin/sh
# updater-source.sh: where the plugin updater and LuCI's version check fetch the package from
# (TXE-12064). Runs on the router against the installed OpenClash, with curl replaced by
# curl-stub.sh, so nothing leaves the router and nothing is installed (the stub's package is
# not a package: opkg's pre-update test refuses it).
# Every plugin URL must be a release URL of txehq/OpenClash, directly or behind the chosen
# GitHub address proxy, and the updater must check the download against the release's
# SHA256SUMS. Prints PASS/FAIL lines; exit 1 on any FAIL.
D=$(cd "$(dirname "$0")" && pwd)
S=/tmp/curl-stub
REL='https://github.com/txehq/OpenClash/releases/'
VER=9.9.9_p9
IPK=luci-app-openclash_${VER}_all.ipk
rm -rf "$S"
mkdir -p "$S/bin"
cp "$D/curl-stub.sh" "$S/bin/curl"
chmod +x "$S/bin/curl"
export PATH="$S/bin:$PATH" STUB_LOG="$S/log" STUB_VER="$VER" STUB_PKG="$S/pkg" STUB_SUMS="$S/sums"
echo "not a package" > "$S/pkg"
fails=0
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1"; fails=$((fails + 1)); }
fresh() { : > "$STUB_LOG"; rm -f /tmp/openclash*_version_history.json /tmp/openclash.log; }
# the plugin URLs of the last run: the package, its sums, the version file and the feeds
plugin_urls() { grep -E 'package/|/releases|\.ipk$|\.apk$|SHA256SUMS|/version$' "$STUB_LOG" | grep -v 'mihomo-oix'; }

# check_urls <name> [<proxy prefix>]: at least one plugin URL, each one ours, none upstream's;
# with a prefix, at least one URL goes through it
check_urls() {
	name=$1
	prefix=$2
	urls=$(plugin_urls)
	if [ -z "$urls" ]; then fail "$name: fetched no plugin URL"; return; fi
	echo "$urls" | sed "s/^/    $name: /"
	bad=$(echo "$urls" | grep -vE "^(https?://[^ ]*/)?(${REL}|https://github.com/txehq/OpenClash/releases\.atom$)")
	if [ -n "$bad" ]; then fail "$name: plugin URLs not on txehq/OpenClash releases: $(echo $bad)"; return; fi
	if [ -n "$prefix" ] && ! echo "$urls" | grep -qF "${prefix}${REL}"; then fail "$name: no URL went through $prefix"; return; fi
	pass "$name"
}

# 1-4: the version check (what LuCI shows and what the updater compares with)
fresh; lua /usr/share/openclash/openclash_version.lua "" 1 1 >/dev/null 2>&1
check_urls "u01 latest version, direct"
grep -q "$VER" /tmp/openclash_version_history.json 2>/dev/null && pass "u01b latest version read: $VER" || fail "u01b latest version not read"
fresh; lua /usr/share/openclash/openclash_version.lua "" 1 0 >/dev/null 2>&1
check_urls "u02 version history (LuCI), direct"
fresh; lua /usr/share/openclash/openclash_version.lua "https://gh-proxy.example/" 1 1 >/dev/null 2>&1
check_urls "u03 latest version, GitHub address proxy" "https://gh-proxy.example/"
fresh; lua /usr/share/openclash/openclash_version.lua "https://fastly.jsdelivr.net/" 1 1 >/dev/null 2>&1
check_urls "u04 latest version, jsDelivr mode (release files are not on jsDelivr: direct)"

# 5: the updater with a SHA256SUMS that does not match the download: it must refuse
echo "0000000000000000000000000000000000000000000000000000000000000000  $IPK" > "$S/sums"
fresh; bash /usr/share/openclash/openclash_update.sh plugin_update >/dev/null 2>&1
check_urls "u05 updater download"
if grep -q 'Checksum mismatch' /tmp/openclash.log 2>/dev/null && ! grep -q 'Download successful' /tmp/openclash.log; then
	pass "u05b a download that does not match SHA256SUMS is refused"
else
	fail "u05b no SHA256SUMS check refused the bad download"
fi
grep -q 'SHA256SUMS' "$STUB_LOG" && pass "u05c SHA256SUMS fetched from the release" || fail "u05c SHA256SUMS not fetched"

# 6: a matching SHA256SUMS: the check passes and the (fake) package reaches the pre-update test
echo "$(sha256sum "$S/pkg" | cut -d' ' -f1)  $IPK" > "$S/sums"
fresh; bash /usr/share/openclash/openclash_update.sh plugin_update "https://gh-proxy.example/" >/dev/null 2>&1
check_urls "u06 updater download through the proxy" "https://gh-proxy.example/"
grep -q 'Checksum Verification Successful' /tmp/openclash.log 2>/dev/null && pass "u06b a matching download passes the SHA256SUMS check" || fail "u06b matching download not accepted"
if grep -q '^https://github.com/txehq/OpenClash/releases/download/.*/SHA256SUMS$' "$STUB_LOG" && ! grep -q '^https://gh-proxy.example/.*SHA256SUMS' "$STUB_LOG"; then
	pass "u06c SHA256SUMS comes directly from github.com, not through the proxy"
else
	fail "u06c SHA256SUMS fetched through the proxy"
fi

# 7: a version picked in LuCI's history list (a direct URL): sums from the same release
fresh; bash /usr/share/openclash/openclash_update.sh plugin_update "" "${REL}download/v${VER}/${IPK}" >/dev/null 2>&1
check_urls "u07 updater, version picked from the history list"
grep -q "${REL}download/v${VER}/SHA256SUMS" "$STUB_LOG" && pass "u07b sums of the picked release" || fail "u07b sums of the picked release not fetched"

# 8: an address of this fork's releases that has no v<tag>/<file> form (latest/download) is refused
fresh; bash /usr/share/openclash/openclash_update.sh plugin_update "" "${REL}latest/download/${IPK}" >/dev/null 2>&1
if grep -q 'No SHA256SUMS to check' /tmp/openclash.log 2>/dev/null && ! grep -q 'Download successful' /tmp/openclash.log; then
	pass "u08 a release address without a tag is refused, not installed unchecked"
else
	fail "u08 a release address without a tag was not refused"
fi

opkg status luci-app-openclash 2>/dev/null | grep '^Version'
rm -rf "$S" /tmp/openclash*_version_history.json /tmp/openclash.ipk
echo "DONE fails=$fails"
[ "$fails" -eq 0 ]
